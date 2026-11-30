package testkit_test

import (
	"context"
	"encoding/json"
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

// handMade is a Response as Do would build it for body, without the checks
// Do makes, so the assertions are tested on their own.
func handMade(status int, body string) testkit.Response {
	r := testkit.Response{Status: status, Header: http.Header{"X-Trace-Id": {"trace"}}, Raw: body}
	_ = json.Unmarshal([]byte(body), &r.Body)
	return r
}

func TestDoRejectsWhatIsNotAnEnvelope(t *testing.T) {
	for _, tt := range []struct {
		desc, body string
		ok         bool
	}{
		{desc: "success, null data", body: `{"code":0,"message":"OK","data":null,"trace_id":"trace"}`, ok: true},
		{desc: "list", body: `{"code":0,"message":"OK","data":{"items":[],"total":0},"trace_id":"trace"}`, ok: true},
		{desc: "failure", body: `{"code":110001,"message":"user not found","data":null,"trace_id":"trace"}`, ok: true},
		{desc: "success, data an empty string", body: `{"code":0,"message":"OK","data":"","trace_id":"trace"}`, ok: true},
		{desc: "top-level null", body: `null`},
		{desc: "not an object", body: `[0]`},
		{desc: "no code", body: `{"message":"OK","data":null,"trace_id":"trace"}`},
		{desc: "null code", body: `{"code":null,"message":"OK","data":null,"trace_id":"trace"}`},
		{desc: "string code", body: `{"code":"0","message":"OK","data":{"items":[],"total":0},"trace_id":"trace"}`},
		{desc: "fractional code", body: `{"code":0.5,"message":"OK","data":null,"trace_id":"trace"}`},
		{desc: "boolean code", body: `{"code":false,"message":"OK","data":null,"trace_id":"trace"}`},
		{desc: "no message", body: `{"code":0,"data":null,"trace_id":"trace"}`},
		{desc: "null message", body: `{"code":0,"message":null,"data":null,"trace_id":"trace"}`},
		{desc: "number message", body: `{"code":0,"message":1,"data":null,"trace_id":"trace"}`},
		{desc: "no data", body: `{"code":0,"message":"OK","trace_id":"trace"}`},
		{desc: "no trace_id", body: `{"code":0,"message":"OK","data":null}`},
		{desc: "null trace_id", body: `{"code":0,"message":"OK","data":null,"trace_id":null}`},
		{desc: "number trace_id", body: `{"code":0,"message":"OK","data":null,"trace_id":1}`},
		{desc: "object trace_id", body: `{"code":0,"message":"OK","data":null,"trace_id":{}}`},
	} {
		t.Run(tt.desc, func(t *testing.T) {
			url := envelopeServer(t, tt.body).URL

			var r testkit.Response
			failed := record(t, func(tb testing.TB) { r = testkit.Do(t.Context(), tb, http.MethodGet, url, "") })

			assert.Equal(t, !tt.ok, failed)
			if tt.ok {
				assert.Equal(t, tt.body, r.Raw)
				assert.Equal(t, handMade(http.StatusOK, tt.body).Body, r.Body, "the body read is the envelope sent")
			}
		})
	}
}

func TestRunDoesNotWaitPastTheDeadlineForADescendantHoldingItsOutput(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	began := time.Now()

	// The shell is killed at the deadline; the sleep it started keeps its
	// stdout open.
	r := testkit.Run(ctx, t, "/bin/sh", nil, "-c", "sleep 3 & wait")

	assert.Less(t, time.Since(began), 2*time.Second)
	assert.NotEqual(t, 0, r.Code)
}

func TestStartedProgramExitsPromptlyWhileADescendantHoldsItsOutput(t *testing.T) {
	// The shell exits at once; the sleep it started keeps its stdout open.
	p := testkit.Start(t.Context(), t, "/bin/sh", nil, "-c", "sleep 3 & exit 0")
	began := time.Now()

	code := p.Exit(t.Context(), t)

	assert.Equal(t, 0, code)
	assert.Less(t, time.Since(began), 2*time.Second)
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
			r := handMade(http.StatusOK, tt.body)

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
			r := handMade(http.StatusNotFound, tt.body)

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
