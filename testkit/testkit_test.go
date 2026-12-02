package testkit_test

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync/atomic"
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

func TestWaitForMatchesALineReadByAnEarlierWait(t *testing.T) {
	// The program exits once it has written both lines: a wait that only
	// looked at new lines would fail at once, not at a timeout.
	p := testkit.Start(t.Context(), t, "/bin/sh", nil, "-c", "printf 'first\\nsecond\\n'")
	is := func(raw string) func(testkit.Line) bool { return func(l testkit.Line) bool { return l.Raw == raw } }

	second := p.WaitFor(t.Context(), t, is("second")) // reads "first" on the way
	var first testkit.Line
	failed := record(t, func(tb testing.TB) { first = p.WaitFor(t.Context(), tb, is("first")) })

	assert.Equal(t, "second", second.Raw)
	assert.False(t, failed)
	assert.Equal(t, "first", first.Raw)
}

func TestWaitForReturnsEachLineOnce(t *testing.T) {
	p := testkit.Start(t.Context(), t, "/bin/sh", nil, "-c", "printf 'x 1\\nx 2\\n'")
	isX := func(l testkit.Line) bool { return strings.HasPrefix(l.Raw, "x ") }

	first := p.WaitFor(t.Context(), t, isX)
	second := p.WaitFor(t.Context(), t, isX)
	failed := record(t, func(tb testing.TB) { p.WaitFor(t.Context(), tb, isX) })

	assert.Equal(t, "x 1", first.Raw)
	assert.Equal(t, "x 2", second.Raw)
	assert.True(t, failed, "no third line: the process exited first")
	assert.Equal(t, []string{"x 1", "x 2"}, []string{p.Seen()[0].Raw, p.Seen()[1].Raw})
}

func TestBinariesBuildsOnceAndRemovesTheBinaryOnClose(t *testing.T) {
	var b testkit.Binaries

	binary := b.Build(t.Context(), t, "./testdata/racy")
	again := b.Build(t.Context(), t, "./testdata/racy")
	r := testkit.Run(t.Context(), t, binary, nil)

	assert.Equal(t, binary, again, "built once")
	assert.Contains(t, r.Stdout, "done")
	if raceEnabled { // the program under test is checked for races as the test is
		assert.Equal(t, 66, r.Code, r.Stderr)
		assert.Contains(t, r.Stderr, "WARNING: DATA RACE")
	} else {
		assert.Equal(t, 0, r.Code, r.Stderr)
	}
	cancelled, cancel := context.WithCancel(t.Context())
	cancel()
	require.ErrorIs(t, b.Close(cancelled), context.Canceled)
	_, err := os.Stat(binary)
	require.NoError(t, err, "a done context removes nothing")
	require.NoError(t, b.Close(t.Context()))
	_, err = os.Stat(binary)
	assert.ErrorIs(t, err, fs.ErrNotExist, "removed on Close")
}

func TestACancelledWaitForLeavesALineReadForTheNextWait(t *testing.T) {
	p := testkit.Start(t.Context(), t, "/bin/sh", nil, "-c", "printf 'first\\nsecond\\n'")
	is := func(raw string) func(testkit.Line) bool { return func(l testkit.Line) bool { return l.Raw == raw } }
	p.WaitFor(t.Context(), t, is("second")) // reads "first" on the way
	cancelled, cancel := context.WithCancel(t.Context())
	cancel()

	failed := record(t, func(tb testing.TB) { p.WaitFor(cancelled, tb, is("first")) })
	first := p.WaitFor(t.Context(), t, is("first"))

	assert.True(t, failed, "a done context fails the wait")
	assert.Equal(t, "first", first.Raw, "the line is still there")
}

func TestAFileAddedToTheProgramRunsTheTestAgain(t *testing.T) {
	main := "package main\n\nimport \"fmt\"\n\nfunc main() { fmt.Println(\"ok\") }\n"

	stale, fresh := changeProgram(t, map[string]string{"main.go": main}, "ok\n",
		"extra.go", "package main\n\nimport \"fmt\"\n\nfunc init() { fmt.Println(\"added\") }\n")

	assert.Equal(t, fresh, stale)
	assert.Contains(t, fresh, `stdout "added\nok\n"`)
}

func TestADirectoryAddedToAnEmbeddedTreeRunsTheTestAgain(t *testing.T) {
	main := `package main

import (
	"embed"
	"fmt"
	"io/fs"
)

//go:embed assets
var assets embed.FS

func main() {
	pages, _ := fs.Glob(assets, "assets/locales/*/page")
	fmt.Println(len(pages))
}
`

	stale, fresh := changeProgram(t, map[string]string{"main.go": main, "assets/locales/en/page": "en"}, "1\n",
		"assets/locales/fr/page", "fr")

	assert.Equal(t, fresh, stale)
	assert.Contains(t, fresh, `stdout "2\n"`)
}

// changeProgram writes a module whose test builds ./program (files) with
// Binaries and checks it prints want, runs go test until the result is
// cached, adds the file name to the program and returns what go test then
// reports, and what it reports with the cache off ("(cached)" and timings
// left out).
func changeProgram(t *testing.T, program map[string]string, want, name, body string) (stale, fresh string) {
	t.Helper()
	root, err := filepath.Abs("..")
	require.NoError(t, err)
	sum, err := os.ReadFile(filepath.Join(root, "go.sum"))
	require.NoError(t, err)
	mod, err := os.ReadFile(filepath.Join(root, "go.mod"))
	require.NoError(t, err)
	// The probe module requires what corekit requires, so its go.mod is
	// complete as written: go neither rewrites it nor downloads anything.
	_, requires, ok := strings.Cut(string(mod), "\n")
	require.True(t, ok)
	dir := t.TempDir()
	files := map[string]string{
		"go.mod": "module probe\n" + requires + "\nrequire github.com/hongling2511/corekit v0.0.0\n\n" +
			"replace github.com/hongling2511/corekit => " + strconv.Quote(root) + "\n",
		"go.sum": string(sum),
		"probe_test.go": `package probe

import (
	"context"
	"testing"

	"github.com/hongling2511/corekit/testkit"
)

func TestProgram(t *testing.T) {
	var b testkit.Binaries
	defer func() { _ = b.Close(context.Background()) }()
	if r := testkit.Run(t.Context(), t, b.Build(t.Context(), t, "./program"), nil); r.Stdout != ` + strconv.Quote(want) + ` {
		t.Fatalf("stdout %q", r.Stdout)
	}
}
`,
	}
	for name, body := range program {
		files[filepath.Join("program", name)] = body
	}
	write := func(name, body string) {
		require.NoError(t, os.MkdirAll(filepath.Dir(filepath.Join(dir, name)), 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644))
	}
	for name, body := range files {
		write(name, body)
	}
	// go test does not cache a result that read a file changed in the last
	// few seconds, so the files are made to look older.
	old := time.Now().Add(-time.Hour) // one time: go test keys a file by its time
	goTest := func(args ...string) string {
		require.NoError(t, filepath.WalkDir(dir, func(path string, _ fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			return os.Chtimes(path, old, old)
		}))
		cmd := exec.CommandContext(t.Context(), "go", append([]string{"test"}, append(args, ".")...)...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "GOFLAGS=-mod=readonly", "GOWORK=off", "GOTOOLCHAIN=local", "GOPROXY=off", "GOSUMDB=off")
		out, _ := cmd.CombinedOutput()
		return string(out)
	}

	first, second := goTest(), goTest()
	require.Contains(t, first, "ok ", first)
	require.Contains(t, second, "(cached)", "the go test cache works for this module")
	write(filepath.Join("program", name), body)
	stale = goTest()
	assert.NotContains(t, stale, "(cached)", "the change runs the test again")
	return outcome(stale), outcome(goTest("-count=1"))
}

// outcome returns go test output without timings or "(cached)".
func outcome(out string) string {
	return regexp.MustCompile(`\t\(cached\)|\t[0-9.]+s| \([0-9.]+s\)`).ReplaceAllString(out, "")
}

// fakeServer is a server Shared can hold, counting its terminations. The
// first failTerminations of them fail.
type fakeServer struct{ terminated, failTerminations int }

func (s *fakeServer) Terminate(context.Context) error {
	s.terminated++
	if s.terminated <= s.failTerminations {
		return errors.New("terminate failed")
	}
	return nil
}

func TestSharedStartsTheServerOnceAndTerminatesItOnce(t *testing.T) {
	started := 0
	srv := &fakeServer{}
	shared := testkit.NewShared(func(context.Context) (*fakeServer, error) {
		started++
		return srv, nil
	})

	assert.Same(t, srv, shared.Get(t.Context(), t))
	assert.Same(t, srv, shared.Get(t.Context(), t))
	assert.Equal(t, 1, started)

	require.NoError(t, shared.Terminate(context.Background()))
	require.NoError(t, shared.Terminate(context.Background()))
	assert.Equal(t, 1, srv.terminated)
}

func TestSharedFailsEveryTestOnceTheServerFailedToStart(t *testing.T) {
	started := 0
	shared := testkit.NewShared(func(context.Context) (*fakeServer, error) {
		started++
		return nil, errors.New("no Docker")
	})

	assert.True(t, record(t, func(tb testing.TB) { shared.Get(t.Context(), tb) }))
	assert.True(t, record(t, func(tb testing.TB) { shared.Get(t.Context(), tb) }))
	assert.Equal(t, 1, started, "not started again")
	require.NoError(t, shared.Terminate(context.Background()), "nothing to terminate")
}

func TestSharedTerminatesNothingWhenNeverUsed(t *testing.T) {
	shared := testkit.NewShared(func(context.Context) (*fakeServer, error) {
		t.Fatal("started")
		return nil, nil
	})

	require.NoError(t, shared.Terminate(context.Background()))
}

func TestSharedGetGivesUpAtItsContextWhileAnotherTestStartsTheServer(t *testing.T) {
	var started atomic.Int32
	entered, release := make(chan struct{}), make(chan struct{})
	srv := &fakeServer{}
	shared := testkit.NewShared(func(context.Context) (*fakeServer, error) {
		started.Add(1)
		close(entered)
		<-release
		return srv, nil
	})
	first := make(chan *fakeServer, 1)
	go func() { first <- shared.Get(t.Context(), t) }()
	<-entered

	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	began := time.Now()
	failed := make(chan bool, 1)
	go func() { failed <- record(t, func(tb testing.TB) { shared.Get(ctx, tb) }) }()
	select {
	case f := <-failed:
		assert.True(t, f, "fails once its context is done")
		assert.Less(t, time.Since(began), 2*time.Second)
	case <-time.After(5 * time.Second):
		close(release)
		t.Fatal("Get still waits for the other test's start after its context is done")
	}

	close(release)
	assert.Same(t, srv, <-first)
	assert.Same(t, srv, shared.Get(t.Context(), t), "a later test gets the same server")
	assert.Equal(t, int32(1), started.Load())
}

func TestSharedTerminateCanBeRetriedAfterAFailure(t *testing.T) {
	srv := &fakeServer{failTerminations: 1}
	shared := testkit.NewShared(func(context.Context) (*fakeServer, error) { return srv, nil })
	shared.Get(t.Context(), t)

	require.Error(t, shared.Terminate(context.Background()))
	require.NoError(t, shared.Terminate(context.Background()), "tried again")
	require.NoError(t, shared.Terminate(context.Background()), "nothing left to terminate")
	assert.Equal(t, 2, srv.terminated)
}
