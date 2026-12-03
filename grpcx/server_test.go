package grpcx_test

import (
	"context"
	"net"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/emptypb"

	"github.com/hongling2511/corekit/grpcx"
	"github.com/hongling2511/corekit/obs"
)

// blockingService has one unary method, /test.Blocking/Wait, which signals
// entered and then waits for release, ignoring its context.
func blockingService(entered, release chan struct{}) *grpc.ServiceDesc {
	return &grpc.ServiceDesc{
		ServiceName: "test.Blocking",
		HandlerType: (*any)(nil),
		Methods: []grpc.MethodDesc{{
			MethodName: "Wait",
			Handler: func(_ any, ctx context.Context, dec func(any) error, interceptor grpc.UnaryServerInterceptor) (any, error) {
				in := new(emptypb.Empty)
				if err := dec(in); err != nil {
					return nil, err
				}
				handler := func(context.Context, any) (any, error) {
					close(entered)
					<-release
					return new(emptypb.Empty), nil
				}
				return interceptor(ctx, in, &grpc.UnaryServerInfo{FullMethod: "/test.Blocking/Wait"}, handler)
			},
		}},
	}
}

// freeAddr returns a local address no one listens on.
func freeAddr(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	addr := ln.Addr().String()
	require.NoError(t, ln.Close())
	return addr
}

// Stop must give up at its deadline even when a handler ignores its
// context: it closes the connections and returns, leaving the handler to
// finish on its own.
func TestStopGivesUpAtItsDeadlineWhileAHandlerKeepsRunning(t *testing.T) {
	tracer, err := obs.NewTracer(t.Context(), obs.NewTracingOptions(), "test")
	require.NoError(t, err)
	addr := freeAddr(t)
	srv := grpcx.New(&grpcx.Options{Addr: addr}, tracer, obs.NewMetrics(), nil)
	entered, release := make(chan struct{}), make(chan struct{})
	srv.RegisterService(blockingService(entered, release), struct{}{})
	started := make(chan error, 1)
	go func() { started <- srv.Start(context.Background()) }()
	defer close(release) // the handler finishes only after the assertions

	conn, err := grpc.NewClient(addr, grpc.WithTransportCredentials(insecure.NewCredentials()))
	require.NoError(t, err)
	defer func() { _ = conn.Close() }()
	called := make(chan error, 1)
	go func() {
		called <- conn.Invoke(context.Background(), "/test.Blocking/Wait", new(emptypb.Empty), new(emptypb.Empty), grpc.WaitForReady(true))
	}()
	select {
	case <-entered:
	case <-time.After(10 * time.Second):
		t.Fatal("the call did not reach the handler")
	}

	const budget = 100 * time.Millisecond
	ctx, cancel := context.WithTimeout(context.Background(), budget)
	defer cancel()
	stopped := make(chan error, 1)
	began := time.Now()
	go func() { stopped <- srv.Stop(ctx) }()

	select {
	case err := <-stopped:
		assert.ErrorIs(t, err, context.DeadlineExceeded)
		assert.Less(t, time.Since(began), budget+time.Second, "Stop returns soon after its deadline")
	case <-time.After(budget + 5*time.Second):
		t.Fatal("Stop did not return after its deadline while the handler kept running")
	}
	select {
	case err := <-called:
		assert.Equal(t, codes.Unavailable, status.Code(err), "the client is cut off: %v", err)
	case <-time.After(5 * time.Second):
		t.Fatal("the client was not cut off")
	}
	select {
	case err := <-started:
		assert.NoError(t, err)
	case <-time.After(5 * time.Second):
		t.Fatal("Start did not return once the server stopped")
	}
}
