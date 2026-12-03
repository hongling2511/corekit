package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	samplev1 "github.com/hongling2511/corekit/cmd/sample/gen/sample/v1"
	"github.com/hongling2511/corekit/errx"
)

// demoGRPC is the DemoService, registered with the demo routes on (see
// demoRoutesEnv): the gRPC counterparts of /demo/panic, /demo/error and
// /demo/slow.
type demoGRPC struct {
	samplev1.UnimplementedDemoServiceServer
}

func (demoGRPC) Panic(context.Context, *samplev1.PanicRequest) (*samplev1.PanicResponse, error) {
	panic("demo panic")
}

func (demoGRPC) Error(context.Context, *samplev1.ErrorRequest) (*samplev1.ErrorResponse, error) {
	return nil, errors.New("dial tcp 10.0.0.7:3306: connection refused")
}

// Slow answers after the wait it is given; when the call's context ends
// first it fails with the context's error, as a call into a dependency would.
func (demoGRPC) Slow(ctx context.Context, req *samplev1.SlowRequest) (*samplev1.SlowResponse, error) {
	wait, err := time.ParseDuration(req.GetWait())
	if err != nil {
		return nil, errx.ErrBind.Wrap(err, "wait")
	}
	slog.InfoContext(ctx, "demo slow call waiting", "wait", wait.String())
	select {
	case <-time.After(wait):
	case <-ctx.Done():
		return nil, fmt.Errorf("demo slow: %w", ctx.Err())
	}
	return &samplev1.SlowResponse{Waited: wait.String()}, nil
}
