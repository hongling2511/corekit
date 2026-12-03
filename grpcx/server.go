// Package grpcx is corekit's gRPC server role: a lifecycle component that
// serves unary RPCs behind a fixed interceptor chain matching httpx's fixed
// middleware chain, and answers a failed call with the status of its error
// code, so callers read the same business code as over HTTP.
//
// A failed call's status has the gRPC code errx derives from the error
// code (errx.Code.GRPCCode), the registered message and a
// google.rpc.ErrorInfo detail in the ErrorDomain whose metadata holds the
// business code under "code" and the trace ID under "trace_id". Every
// response also carries the trace ID in the x-trace-id header metadata.
//
// Only unary RPCs are served: a streaming RPC is refused with Unimplemented,
// so that no call bypasses the interceptor chain.
package grpcx

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"sync/atomic"

	"google.golang.org/grpc"

	"github.com/hongling2511/corekit/auth"
	"github.com/hongling2511/corekit/obs"
)

// Server is a gRPC server component.
type Server struct {
	opts     Options
	srv      *grpc.Server
	stopping atomic.Bool // the server is stopping at once, cancelling the calls in flight
}

// New returns a server configured by opts. Every call runs behind the
// fixed interceptor chain recovery → tracing → access log → metrics, which
// matches httpx's fixed middleware chain and cannot be turned off or
// reordered; calls are traced with tracer and recorded into metrics. With
// a strategy, every call is then authenticated with it, as the HTTP auth
// middleware authenticates requests (see authenticate); with nil, calls
// are not authenticated.
func New(opts *Options, tracer *obs.Tracer, m *obs.Metrics, strategy auth.Strategy) *Server {
	s := &Server{opts: *opts}
	chain := []grpc.UnaryServerInterceptor{recovery(&s.stopping), tracing(tracer), accessLog, metrics(m)}
	if strategy != nil {
		chain = append(chain, authenticate(strategy))
	}
	chain = append(chain, answer)
	s.srv = grpc.NewServer(grpc.ChainUnaryInterceptor(chain...), grpc.StreamInterceptor(refuseStreams))
	return s
}

// RegisterService registers a service and its implementation, as the
// generated Register<Service>Server functions do: a Server is a
// grpc.ServiceRegistrar. Register every service before Start.
func (s *Server) RegisterService(desc *grpc.ServiceDesc, impl any) { s.srv.RegisterService(desc, impl) }

// Name returns "grpc".
func (s *Server) Name() string { return "grpc" }

// Start listens on the configured address and serves until Stop, or until
// ctx is cancelled, which stops the server at once.
func (s *Server) Start(ctx context.Context) error {
	if !s.opts.Enabled() {
		return errors.New("grpc.addr: empty; a server without an address serves nothing")
	}
	ln, err := new(net.ListenConfig).Listen(ctx, "tcp", s.opts.Addr)
	if err != nil {
		return err
	}
	slog.InfoContext(ctx, "grpc server listening", "addr", ln.Addr().String())
	served := make(chan error, 1)
	go func() { served <- s.srv.Serve(ln) }()
	select {
	case err = <-served:
	case <-ctx.Done():
		s.stopping.Store(true)
		s.srv.Stop()
		err = <-served
	}
	if errors.Is(err, grpc.ErrServerStopped) {
		return nil
	}
	return err
}

// Stop stops accepting connections and waits for the calls in flight to
// finish. When ctx is done first it closes every connection, which cancels
// the calls in flight and cuts their clients off with Unavailable, and
// returns ctx's error at once: a handler that ignores its context finishes
// on its own, unwaited.
func (s *Server) Stop(ctx context.Context) error {
	done := make(chan struct{})
	go func() {
		s.srv.GracefulStop()
		close(done)
	}()
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		s.stopping.Store(true)
		s.srv.Stop() // does not wait for the handlers, nor does Stop now
		return ctx.Err()
	}
}
