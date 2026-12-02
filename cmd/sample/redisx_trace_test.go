package main_test

import (
	"context"
	"testing"

	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/hongling2511/corekit/obs"
	"github.com/hongling2511/corekit/redisx"
	"github.com/hongling2511/corekit/testkit"
)

// A program that uses the library's tracer and Redis client directly, with
// no middleware putting a trace ID in the log context.
func TestRedisCallsUnderASpanAreItsChildrenWithoutALogTraceID(t *testing.T) {
	t.Parallel()
	srv := testkit.StartRedis(t.Context(), t)
	recv := startOTLPReceiver(t, 0)
	ctx := t.Context()
	tracer, err := obs.NewTracer(ctx, &obs.TracingOptions{Endpoint: recv.root + "/v1/traces"}, "redisx-test")
	require.NoError(t, err)
	rdb := redisx.New(&redisx.Options{Addr: srv.Addr()}, tracer)
	t.Cleanup(func() { _ = rdb.Close() })

	spanCtx, _, end := tracer.StartServerSpan(ctx, "parent", nil)
	require.NoError(t, rdb.Set(spanCtx, "k", "v", 0).Err())
	_, err = rdb.Pipelined(spanCtx, func(p redis.Pipeliner) error {
		p.Incr(spanCtx, "n")
		return nil
	})
	require.NoError(t, err)
	end()
	// Without a span: neither the call nor the readiness check starts a trace.
	require.NoError(t, rdb.Echo(context.Background(), "hi").Err())
	require.NoError(t, redisx.Ping(ctx, rdb))
	require.NoError(t, tracer.Stop(ctx))

	var all []span
	for _, e := range recv.got() {
		all = append(all, decodeSpans(t, e.body)...)
	}
	var parent span
	var roots, children []string
	for _, sp := range all {
		if sp.parentID == "" {
			roots = append(roots, sp.name)
		}
		if sp.name == "parent" {
			parent = sp
		}
	}
	for _, sp := range all {
		if parent.spanID != "" && sp.parentID == parent.spanID {
			children = append(children, sp.name)
		}
	}
	assert.Equal(t, []string{"parent"}, roots)
	assert.Contains(t, children, "redis SET")
	assert.Contains(t, children, "redis PIPELINE")
}
