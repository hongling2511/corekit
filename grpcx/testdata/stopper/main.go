// Command stopper serves a grpcx.Server with one unary method,
// /test.Blocking/Wait, whose handler logs "handler entered" and then never
// returns, ignoring its context. On SIGTERM it calls Stop with the budget
// its only argument gives, logs "stop returned" with Stop's error and how
// long it took, then logs "start returned" once Start has returned and
// exits 0, the handler still blocked. Every record is a JSON line on stdout.
package main

import (
	"context"
	"log/slog"
	"os"
	"os/signal"
	"syscall"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/protobuf/types/known/emptypb"

	"github.com/hongling2511/corekit/grpcx"
	"github.com/hongling2511/corekit/obs"
)

func main() {
	slog.SetDefault(slog.New(slog.NewJSONHandler(os.Stdout, nil)))
	if err := run(); err != nil {
		slog.Error("stopper failed", "error", err.Error())
		os.Exit(1)
	}
}

func run() error {
	budget, err := time.ParseDuration(os.Args[1])
	if err != nil {
		return err
	}
	sig, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM)
	defer stop()
	tracer, err := obs.NewTracer(context.Background(), obs.NewTracingOptions(), "stopper")
	if err != nil {
		return err
	}
	srv := grpcx.New(&grpcx.Options{Addr: "127.0.0.1:0"}, tracer, obs.NewMetrics(), nil)
	srv.RegisterService(blocking(), struct{}{})
	started := make(chan error, 1)
	go func() { started <- srv.Start(context.Background()) }()

	<-sig.Done()
	ctx, cancel := context.WithTimeout(context.Background(), budget)
	defer cancel()
	began := time.Now()
	err = srv.Stop(ctx)
	slog.Info("stop returned", "error", errString(err), "took_ms", time.Since(began).Milliseconds())
	slog.Info("start returned", "error", errString(<-started))
	return nil
}

func errString(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

// blocking describes the service of /test.Blocking/Wait.
func blocking() *grpc.ServiceDesc {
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
				handler := func(ctx context.Context, _ any) (any, error) {
					slog.InfoContext(ctx, "handler entered")
					select {} // never returns, whatever its context says
				}
				return interceptor(ctx, in, &grpc.UnaryServerInfo{FullMethod: "/test.Blocking/Wait"}, handler)
			},
		}},
	}
}
