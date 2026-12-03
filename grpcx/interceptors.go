package grpcx

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"runtime/debug"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"google.golang.org/genproto/googleapis/rpc/errdetails"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/peer"
	"google.golang.org/grpc/status"

	"github.com/hongling2511/corekit/auth"
	"github.com/hongling2511/corekit/errx"
	"github.com/hongling2511/corekit/log"
	"github.com/hongling2511/corekit/obs"
)

// TraceIDHeader is the response header metadata key that carries the
// call's trace ID, as X-Trace-Id does over HTTP.
const TraceIDHeader = "x-trace-id"

// ErrorDomain is the domain of the google.rpc.ErrorInfo a failed call's
// status carries; its metadata holds the business error code under "code"
// and the trace ID under "trace_id".
const ErrorDomain = "corekit"

// call is the state the interceptors of one call share: the latest context
// an interceptor derived, which the outer ones log with once the call ends,
// as httpx's middlewares log with the request's latest context; and whether
// the server is stopping at once, cancelling the calls in flight.
type call struct {
	ctx      context.Context
	stopping *atomic.Bool
}

type callKey struct{}

// remember makes ctx the call's latest context and returns it.
func remember(ctx context.Context) context.Context {
	if c, ok := ctx.Value(callKey{}).(*call); ok {
		c.ctx = ctx
	}
	return ctx
}

// latest returns the call's latest context, or ctx outside a call.
func latest(ctx context.Context) context.Context {
	if c, ok := ctx.Value(callKey{}).(*call); ok {
		return c.ctx
	}
	return ctx
}

// recovery is the outermost interceptor. It turns a panic in the rest of
// the chain into the failure for errx.ErrInternal (see failure), logging the
// panic and its stack. The server keeps serving. stopping tells whether the
// server is stopping at once.
func recovery(stopping *atomic.Bool) grpc.UnaryServerInterceptor {
	return func(ctx context.Context, req any, _ *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (resp any, err error) {
		ctx = context.WithValue(ctx, callKey{}, &call{ctx: ctx, stopping: stopping})
		defer func() {
			if r := recover(); r != nil {
				slog.ErrorContext(latest(ctx), "panic recovered", "panic", fmt.Sprint(r), "stack", string(debug.Stack()))
				resp, err = nil, failure(latest(ctx), errx.ErrInternal.Wrap(fmt.Errorf("panic: %v", r), "recovered"))
			}
		}()
		return handler(ctx, req)
	}
}

// clientGone reports whether the call's context was cancelled by its
// client: gRPC cancels it too when the server stops at once, which is not
// the client's doing.
func clientGone(ctx context.Context) bool {
	c, ok := ctx.Value(callKey{}).(*call)
	return errors.Is(ctx.Err(), context.Canceled) && (!ok || !c.stopping.Load())
}

// answer is the innermost interceptor: it answers the handler's error with
// its status (see failure), as an HTTP handler answers with httpx.Fail.
func answer(ctx context.Context, req any, _ *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (any, error) {
	resp, err := handler(ctx, req)
	if err != nil {
		return nil, failure(ctx, err)
	}
	return resp, nil
}

// failure returns the status for err: the error code errx translates it to
// gives the gRPC code (errx.Code.GRPCCode) and the message, and an ErrorInfo
// detail carries the business code and the trace ID. An error without a
// registered code answers as errx.ErrInternal; one that is the call's own
// deadline answers as errx.ErrRequestTimeout, and its cancellation by the
// client as errx.ErrClientClosedRequest (a cancellation by the server
// stopping at once stays errx.ErrInternal). The error itself, with its internal details,
// goes only to the log.
func failure(ctx context.Context, err error) error {
	code := errx.Translate(err)
	if code == errx.ErrInternal && !errors.Is(err, errx.ErrInternal) { // no registered code
		switch {
		case errors.Is(err, context.DeadlineExceeded) && errors.Is(ctx.Err(), context.DeadlineExceeded):
			code = errx.ErrRequestTimeout
		case errors.Is(err, context.Canceled) && clientGone(ctx):
			code = errx.ErrClientClosedRequest
		}
	}
	level := slog.LevelWarn
	if code.HTTPStatus() >= http.StatusInternalServerError {
		level = slog.LevelError
	}
	slog.Log(ctx, level, "request failed", "code", code.Code(), "error", err.Error())
	st := status.New(codes.Code(code.GRPCCode()), code.Message())
	detailed, derr := st.WithDetails(&errdetails.ErrorInfo{
		Reason:   "ERROR_CODE",
		Domain:   ErrorDomain,
		Metadata: map[string]string{"code": strconv.Itoa(code.Code()), "trace_id": log.TraceID(ctx)},
	})
	if derr != nil {
		return st.Err()
	}
	return detailed.Err()
}

// tracing starts a server span for every call, continuing the upstream
// trace of a traceparent metadata entry. The trace ID goes into the call's
// context (see log.TraceID) and the x-trace-id response header.
func tracing(tracer *obs.Tracer) grpc.UnaryServerInterceptor {
	return func(ctx context.Context, req any, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (any, error) {
		ctx, traceID, end := tracer.StartServerSpan(ctx, strings.TrimPrefix(info.FullMethod, "/"), incomingHeader(ctx))
		defer end()
		ctx = remember(log.WithTraceID(ctx, traceID))
		_ = grpc.SetHeader(ctx, metadata.Pairs(TraceIDHeader, traceID))
		return handler(ctx, req)
	}
}

// incomingHeader returns the call's request metadata as an HTTP header.
func incomingHeader(ctx context.Context) http.Header {
	md, _ := metadata.FromIncomingContext(ctx)
	h := http.Header{}
	for k, vs := range md {
		for _, v := range vs {
			h.Add(k, v)
		}
	}
	return h
}

// accessLog logs one "grpc request" record per call, with the call's latest
// context, so the record carries the trace ID and the caller's identity, and
// with the server's outcome as its code (see finalCode).
func accessLog(ctx context.Context, req any, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (resp any, err error) {
	began := time.Now()
	panicked := true
	defer func() {
		attrs := []any{"method", info.FullMethod, "code", finalCode(err, panicked).String(), "duration", time.Since(began)}
		if p, ok := peer.FromContext(ctx); ok {
			attrs = append(attrs, "peer", p.Addr.String())
		}
		slog.InfoContext(latest(ctx), "grpc request", attrs...)
	}()
	resp, err = handler(ctx, req)
	panicked = false
	return resp, err
}

// authenticate lets through only calls strategy accepts, with the context
// auth.Authenticate returns, so every layer below sees the identity; any
// other is answered with the strategy's error (see failure), such as
// errx.ErrUnauthenticated. The strategy sees the call as an HTTP request:
// a POST to the full method whose header is the call's request metadata,
// so authorization metadata is its Authorization header.
func authenticate(strategy auth.Strategy) grpc.UnaryServerInterceptor {
	return func(ctx context.Context, req any, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (any, error) {
		r, err := http.NewRequestWithContext(ctx, http.MethodPost, info.FullMethod, http.NoBody)
		if err != nil {
			return nil, failure(ctx, err)
		}
		r.Header = incomingHeader(ctx)
		ctx, err = auth.Authenticate(ctx, r, strategy)
		if err != nil {
			return nil, failure(ctx, err)
		}
		return handler(remember(ctx), req)
	}
}

// metrics records every call into m, with the server's outcome as its code
// (see finalCode).
func metrics(m *obs.Metrics) grpc.UnaryServerInterceptor {
	return func(ctx context.Context, req any, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (resp any, err error) {
		began := time.Now()
		panicked := true
		defer func() {
			m.RecordGRPCCall(latest(ctx), info.FullMethod, finalCode(err, panicked).String(), time.Since(began))
		}()
		resp, err = handler(ctx, req)
		panicked = false
		return resp, err
	}
}

// finalCode is the server's outcome of a call that ended with err, a
// status: the code it answered, Internal when it panicked. The caller may
// see another one its own side produced, such as DeadlineExceeded when its
// deadline passed first or Unavailable when the connection was cut.
func finalCode(err error, panicked bool) codes.Code {
	if panicked {
		return codes.Internal
	}
	return status.Code(err)
}

// refuseStreams refuses every streaming call: the interceptor chain covers
// unary calls only.
func refuseStreams(any, grpc.ServerStream, *grpc.StreamServerInfo, grpc.StreamHandler) error {
	return status.Error(codes.Unimplemented, "streaming calls are not served")
}
