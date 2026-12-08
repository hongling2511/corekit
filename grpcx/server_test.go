package grpcx_test

import (
	"context"
	"os"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/emptypb"

	"github.com/hongling2511/corekit/testkit"
)

var binaries testkit.Binaries

func TestMain(m *testing.M) {
	code := m.Run()
	if err := binaries.Close(context.Background()); err != nil {
		code = 1
	}
	os.Exit(code)
}

// msg matches the log record with message m.
func msg(m string) func(testkit.Line) bool {
	return func(l testkit.Line) bool { return l.String("msg") == m }
}

// Stop must give up at its deadline even when a handler ignores its
// context: it closes the connections and returns, leaving the handler
// running. The program under test (testdata/stopper) serves such a handler
// and calls Stop on SIGTERM; with a Stop that waits for the handler it
// never writes "stop returned".
func TestStopGivesUpAtItsDeadlineWhileAHandlerKeepsRunning(t *testing.T) {
	const budget = 100 * time.Millisecond
	p := testkit.Start(t.Context(), t, binaries.Build(t.Context(), t, "./testdata/stopper"), nil, budget.String())
	addr := p.WaitFor(t.Context(), t, msg("grpc server listening")).String("addr")
	require.NotEmpty(t, addr)

	conn, err := grpc.NewClient(addr, grpc.WithTransportCredentials(insecure.NewCredentials()))
	require.NoError(t, err)
	defer func() { _ = conn.Close() }()
	called := make(chan error, 1)
	go func() {
		called <- conn.Invoke(t.Context(), "/test.Blocking/Wait", new(emptypb.Empty), new(emptypb.Empty))
	}()
	p.WaitFor(t.Context(), t, msg("handler entered"))

	require.NoError(t, p.Signal(t.Context(), syscall.SIGTERM))
	stopped := p.WaitFor(t.Context(), t, msg("stop returned"))

	assert.Equal(t, "context deadline exceeded", stopped.String("error"))
	took, ok := stopped.Fields["took_ms"].(float64)
	require.True(t, ok, stopped.Raw)
	assert.Less(t, took, float64((budget + time.Second).Milliseconds()), "Stop returns soon after its deadline")
	select {
	case err := <-called:
		assert.Equal(t, codes.Unavailable, status.Code(err), "the client is cut off: %v", err)
	case <-time.After(testkit.WaitTimeout):
		t.Fatal("the client was not cut off")
	}
	assert.Empty(t, p.WaitFor(t.Context(), t, msg("start returned")).String("error"))
	assert.Equal(t, 0, p.Exit(t.Context(), t), p.Stderr())
}
