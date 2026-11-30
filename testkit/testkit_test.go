package testkit_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"runtime"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/hongling2511/corekit/testkit"
)

// recorder is a testing.TB that records failures instead of failing the
// test, so a check can be shown to fail.
type recorder struct {
	testing.TB
	failed bool
}

func (r *recorder) Helper()                   {}
func (r *recorder) Errorf(string, ...any)     { r.failed = true }
func (r *recorder) Fatalf(f string, a ...any) { r.failed = true; runtime.Goexit() }
func (r *recorder) Fatal(...any)              { r.failed = true; runtime.Goexit() }

// record runs f with a recorder and reports whether it recorded a failure.
func record(t *testing.T, f func(tb testing.TB)) bool {
	r := &recorder{TB: t}
	done := make(chan struct{})
	go func() {
		defer close(done)
		f(r)
	}()
	<-done
	return r.failed
}

func TestRunEndsTheProgramAtTheContextDeadline(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
	defer cancel()
	began := time.Now()

	r := testkit.Run(ctx, t, "/bin/sleep", nil, "5")

	assert.Less(t, time.Since(began), 2*time.Second)
	assert.NotEqual(t, 0, r.Code, "killed, not finished")
}

func TestRunDoesNotStartTheProgramWithADoneContext(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	assert.True(t, record(t, func(tb testing.TB) { testkit.Run(ctx, tb, "/bin/sleep", nil, "0.25") }))
}

func TestStartedProgramEndsAtTheContextDeadline(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
	defer cancel()
	p := testkit.Start(ctx, t, "/bin/sleep", nil, "5")

	assert.NotEqual(t, 0, p.Exit(t.Context(), t))
}

func TestWaitForGivesUpAtTheContextDeadline(t *testing.T) {
	p := testkit.Start(t.Context(), t, "/bin/sleep", nil, "5")
	ctx, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
	defer cancel()
	began := time.Now()

	failed := record(t, func(tb testing.TB) { p.WaitFor(ctx, tb, func(testkit.Line) bool { return true }) })

	assert.True(t, failed)
	assert.Less(t, time.Since(began), 2*time.Second)
}

func TestDoFailsWithADoneContext(t *testing.T) {
	srv := envelopeServer(t, `{"code":0,"message":"OK","data":null,"trace_id":"trace"}`)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	assert.True(t, record(t, func(tb testing.TB) { testkit.Do(ctx, tb, http.MethodGet, srv.URL, "") }))
}

// envelopeServer answers every request with 200, X-Trace-Id: trace and body.
func envelopeServer(t *testing.T, body string) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("X-Trace-Id", "trace")
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestAssertOKRequiresEveryEnvelopeField(t *testing.T) {
	for _, tt := range []struct {
		desc, body string
		ok         bool
	}{
		{desc: "complete, null data", body: `{"code":0,"message":"OK","data":null,"trace_id":"trace"}`, ok: true},
		{desc: "complete, with data", body: `{"code":0,"message":"OK","data":{"id":"1"},"trace_id":"trace"}`, ok: true},
		{desc: "no code", body: `{"message":"OK","data":null,"trace_id":"trace"}`},
		{desc: "null code", body: `{"code":null,"message":"OK","data":null,"trace_id":"trace"}`},
		{desc: "string code", body: `{"code":"0","message":"OK","data":null,"trace_id":"trace"}`},
		{desc: "no data", body: `{"code":0,"message":"OK","trace_id":"trace"}`},
		{desc: "no message", body: `{"code":0,"data":null,"trace_id":"trace"}`},
	} {
		t.Run(tt.desc, func(t *testing.T) {
			r := testkit.Do(t.Context(), t, http.MethodGet, envelopeServer(t, tt.body).URL, "")

			var ok bool
			failed := record(t, func(tb testing.TB) { ok = testkit.AssertOK(tb, r, nil) })

			assert.Equal(t, tt.ok, ok)
			assert.Equal(t, !tt.ok, failed)
		})
	}
}

func TestAssertFailRequiresEveryEnvelopeField(t *testing.T) {
	for _, tt := range []struct {
		desc, body string
		ok         bool
	}{
		{desc: "complete", body: `{"code":110001,"message":"user not found","data":null,"trace_id":"trace"}`, ok: true},
		{desc: "no data", body: `{"code":110001,"message":"user not found","trace_id":"trace"}`},
		{desc: "data not null", body: `{"code":110001,"message":"user not found","data":{},"trace_id":"trace"}`},
		{desc: "no code", body: `{"message":"user not found","data":null,"trace_id":"trace"}`},
	} {
		t.Run(tt.desc, func(t *testing.T) {
			r := testkit.Do(t.Context(), t, http.MethodGet, envelopeServer(t, tt.body).URL, "")
			r.Status = http.StatusNotFound

			var ok bool
			failed := record(t, func(tb testing.TB) { ok = testkit.AssertFail(tb, r, http.StatusNotFound, 110001, "user not found") })

			assert.Equal(t, tt.ok, ok)
			assert.Equal(t, !tt.ok, failed)
		})
	}
}

func TestNewDatabaseFailsWithADoneContext(t *testing.T) {
	m, err := testkit.StartMySQL(t.Context())
	require.NoError(t, err)
	t.Cleanup(func() { _ = m.Terminate(context.Background()) })
	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	assert.True(t, record(t, func(tb testing.TB) { m.NewDatabase(ctx, tb) }))
}
