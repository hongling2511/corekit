// Package httpx is corekit's HTTP server role: a lifecycle component that
// serves a gin router behind the fixed middleware chain, and the only two
// ways to answer a request, OK and Fail, which write the response envelope
// {code, message, data, trace_id}.
//
// gin.Context stops at the handler: a handler binds the request, calls the
// service layer with the request context (c.Request.Context()) and plain
// structs, and answers with OK, List or Fail.
//
// gin's mode is process-wide and left to the program: in its default debug
// mode gin prints route tables and warnings to stdout, so a program that
// logs JSON to stdout calls gin.SetMode(gin.ReleaseMode) in main.
package httpx

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"sync/atomic"

	"github.com/gin-gonic/gin"

	"github.com/hongling2511/corekit/errx"
	"github.com/hongling2511/corekit/middleware"
	"github.com/hongling2511/corekit/obs"
)

// Server is an HTTP server component. It is also the http.Handler it
// serves.
type Server struct {
	opts    Options
	srv     *http.Server
	closing atomic.Bool // Start is closing the server at once
}

// New returns a server configured by opts whose routes are declared by
// routes. Every route, and the answer to an unmatched one, runs behind the
// fixed middleware chain Recovery → Tracing → AccessLog → Metrics, which
// cannot be turned off or reordered, and then behind the optional
// middlewares, in order (see middleware.Registry); requests are traced with
// tracer and recorded into metrics.
func New(opts *Options, tracer *obs.Tracer, metrics *obs.Metrics, routes func(r gin.IRouter), optional ...gin.HandlerFunc) *Server {
	s := &Server{opts: *opts}
	engine := gin.New()
	engine.Use(s.keepOriginalRequest, middleware.Recovery(Fail), middleware.Tracing(tracer), middleware.AccessLog(), middleware.Metrics(metrics))
	engine.Use(optional...)
	// No automatic redirects (/users/ → /users, case or path fixes): such a
	// path is unmatched and answers with the envelope like any other.
	engine.RedirectTrailingSlash = false
	engine.RedirectFixedPath = false
	engine.HandleMethodNotAllowed = true
	engine.NoRoute(func(c *gin.Context) { Fail(c, errx.ErrRouteNotFound) })
	engine.NoMethod(func(c *gin.Context) { Fail(c, errx.ErrMethodNotAllowed) })
	routes(engine)
	s.srv = &http.Server{
		Handler:      engine,
		ReadTimeout:  opts.ReadTimeout,
		WriteTimeout: opts.WriteTimeout,
		IdleTimeout:  opts.IdleTimeout,
	}
	return s
}

// ServeHTTP serves one request through the fixed chain and the routes.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) { s.srv.Handler.ServeHTTP(w, r) }

// Name returns "http".
func (s *Server) Name() string { return "http" }

// Start listens on the configured address and serves until Stop, or until
// ctx is cancelled, which closes the server at once.
func (s *Server) Start(ctx context.Context) error {
	ln, err := new(net.ListenConfig).Listen(ctx, "tcp", s.opts.Addr)
	if err != nil {
		return err
	}
	slog.InfoContext(ctx, "http server listening", "addr", ln.Addr().String(), "tls", s.opts.TLS.Enabled())
	served := make(chan error, 1)
	go func() {
		if s.opts.TLS.Enabled() {
			served <- s.srv.ServeTLS(ln, s.opts.TLS.CertFile, s.opts.TLS.KeyFile)
			return
		}
		served <- s.srv.Serve(ln)
	}()
	select {
	case err = <-served:
	case <-ctx.Done():
		s.closing.Store(true)
		_ = s.srv.Close()
		err = <-served
	}
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}

// Stop stops accepting connections and waits for the requests in flight to
// finish, giving up when ctx is done.
func (s *Server) Stop(ctx context.Context) error { return s.srv.Shutdown(ctx) }

// originalRequestKey is the gin key of the request as net/http handed it to
// the server: its context, before any middleware derived its own, and
// whether Start is closing the server at once.
type originalRequestKey struct{}

type originalRequest struct {
	ctx     context.Context
	closing *atomic.Bool
}

func (s *Server) keepOriginalRequest(c *gin.Context) {
	c.Set(originalRequestKey{}, originalRequest{ctx: c.Request.Context(), closing: &s.closing})
}

// clientGone reports whether the request was cancelled because its client
// went away: net/http cancels its own request context, with no cause, when
// it sees the connection end. A context derived by a middleware, one
// cancelled with a cause (such as a BaseContext cancelled with one) and the
// server closing at once (see Start) are not the client's doing.
//
// The closing flag is read when Fail runs and wins: once Start is closing the
// server, the cancellation is not the client's doing even if its client went
// away too. A Fail that ran before is not revisited.
//
// What it cannot tell apart, because net/http cancels the request context
// the same way, with no cause, in each case:
//   - a program that serves Server through its own http.Server and closes
//     that server, or cancels its BaseContext without a cause;
//   - a client that only closes its sending side and still reads, which
//     net/http itself takes for the connection ending;
//   - Options.ReadTimeout (http.read_timeout) cutting off a slow upload while
//     the handler reads the body: the read fails with an i/o timeout (Bind
//     returns it as errx.ErrBind) and the request context is cancelled, so a
//     later failure with that cancellation counts as the client's.
func clientGone(c *gin.Context) bool {
	v, _ := c.Get(originalRequestKey{})
	r, ok := v.(originalRequest)
	return ok && context.Cause(r.ctx) == context.Canceled && !r.closing.Load()
}
