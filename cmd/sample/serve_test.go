package main_test

import (
	"encoding/json"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/hongling2511/corekit/testkit"
)

// logLine is one JSON log line of `serve`.
type logLine struct {
	Msg       string `json:"msg"`
	Level     string `json:"level"`
	Component string `json:"component"`
	TraceID   string `json:"trace_id"`
	Status    int    `json:"status"`
	Route     string `json:"route"`
	raw       string
}

// serving is a running `sample serve` process.
type serving struct {
	*testkit.Process
}

// startServe brings a fresh database to the latest version with `sample
// migrate`, then starts `sample serve` on it, on random local ports, with
// args (which may name another --db.dsn) and a clean environment plus env.
func startServe(t *testing.T, env []string, args ...string) *serving {
	t.Helper()
	return startServeOn(t, migratedDatabase(t), env, args...)
}

// startServeOn starts `sample serve` like startServe, on the database dsn
// names, already migrated.
func startServeOn(t *testing.T, dsn string, env []string, args ...string) *serving {
	t.Helper()
	args = append([]string{"serve", "--http.addr=127.0.0.1:0", "--admin.addr=127.0.0.1:0", "--db.dsn=" + dsn}, args...)
	return &serving{testkit.Start(t.Context(), t, sampleBinary(t), env, args...)}
}

func toLogLine(l testkit.Line) logLine {
	ll := logLine{raw: l.Raw}
	_ = json.Unmarshal([]byte(l.Raw), &ll)
	return ll
}

// waitFor reads log lines until one has msg and component (if not empty),
// and returns it.
func (s *serving) waitFor(t *testing.T, msg, component string) logLine {
	t.Helper()
	return toLogLine(s.WaitFor(t.Context(), t, func(l testkit.Line) bool {
		return l.String("msg") == msg && (component == "" || l.String("component") == component)
	}))
}

// seen returns the log lines read so far.
func (s *serving) seen() []logLine {
	var lines []logLine
	for _, l := range s.Seen() {
		lines = append(lines, toLogLine(l))
	}
	return lines
}

// exit waits for the process to end and returns its exit code and the
// component events ("msg component") it logged.
func (s *serving) exit(t *testing.T) (code int, events []string) {
	t.Helper()
	code = s.Exit(t.Context(), t)
	for _, l := range s.seen() {
		if l.Component != "" {
			events = append(events, l.Msg+" "+l.Component)
		}
	}
	return code, events
}

func TestServeStopsInReverseOrderOnSignal(t *testing.T) {
	t.Parallel()
	for _, sig := range []syscall.Signal{syscall.SIGINT, syscall.SIGTERM} {
		t.Run(sig.String(), func(t *testing.T) {
			s := startServe(t, nil)
			s.waitFor(t, "component starting", "second")

			require.NoError(t, s.Signal(t.Context(), sig))
			code, events := s.exit(t)

			assert.Equal(t, 0, code, s.Stderr())
			assert.Equal(t, []string{
				"component starting tracing",
				"component starting admin",
				"component starting http",
				"component starting second",
				"component starting drain",
				"component stopping drain",
				"component stopped drain",
				"component stopping second",
				"component stopped second",
				"component stopping http",
				"component stopped http",
				"component stopping admin",
				"component stopped admin",
				"component stopping tracing",
				"component stopped tracing",
			}, events)
		})
	}
}

func TestServeExitsWhenAComponentHangsPastTheShutdownTimeout(t *testing.T) {
	s := startServe(t, []string{"SAMPLE_DEMO_HANG=true"}, "--shutdown.timeout=200ms")
	s.waitFor(t, "component starting", "second")

	began := time.Now()
	require.NoError(t, s.Signal(t.Context(), syscall.SIGTERM))
	code, events := s.exit(t)

	assert.NotEqual(t, 0, code)
	assert.Less(t, time.Since(began), 5*time.Second)
	assert.Contains(t, s.Stderr(), "stop timed out after 200ms")
	assert.Equal(t, []string{
		"component starting tracing",
		"component starting admin",
		"component starting http",
		"component starting second",
		"component starting drain",
		"component stopping drain",
		"component stopped drain",
		"component stopping second",
	}, events)
}

func TestServeStopsTheOthersWhenAComponentFails(t *testing.T) {
	t.Parallel()
	s := startServe(t, []string{"SAMPLE_DEMO_FAIL=100ms"})

	code, events := s.exit(t)

	assert.NotEqual(t, 0, code)
	assert.Contains(t, s.Stderr(), "component second: demo failure")
	assert.Equal(t, []string{
		"component starting tracing",
		"component starting admin",
		"component starting http",
		"component starting second",
		"component starting drain",
		"component failed second",
		"component stopping drain",
		"component stopped drain",
		"component stopping http",
		"component stopped http",
		"component stopping admin",
		"component stopped admin",
		"component stopping tracing",
		"component stopped tracing",
	}, events)
}

func TestShutdownTimeoutMustBePositive(t *testing.T) {
	t.Parallel()
	r := run(t, nil, "serve", "--shutdown.timeout=0s")

	assert.NotEqual(t, 0, r.code)
	assert.Contains(t, r.stderr, "shutdown.timeout")
}

func TestServeSecondSignalEndsTheProcessAtOnce(t *testing.T) {
	s := startServe(t, []string{"SAMPLE_DEMO_HANG=true"}, "--shutdown.timeout=1m")
	s.waitFor(t, "component starting", "second")

	require.NoError(t, s.Signal(t.Context(), syscall.SIGTERM))
	s.waitFor(t, "component stopping", "second")
	began := time.Now()
	require.NoError(t, s.Signal(t.Context(), syscall.SIGTERM))
	code, _ := s.exit(t)

	assert.Equal(t, -1, code, "killed by the signal")
	assert.Less(t, time.Since(began), 5*time.Second)
}

func TestInvalidDemoSettingsAreRejected(t *testing.T) {
	t.Parallel()
	for _, env := range []string{"SAMPLE_DEMO_FAIL=-1s", "SAMPLE_DEMO_FAIL=soon", "SAMPLE_DEMO_HANG=maybe", "SAMPLE_DEMO_ROUTES=maybe"} {
		t.Run(env, func(t *testing.T) {
			r := run(t, []string{env}, "serve")

			assert.NotEqual(t, 0, r.code)
			name, _, _ := strings.Cut(env, "=")
			assert.Contains(t, r.stderr, name)
		})
	}
}

func TestDemoSettingsDoNotAffectOperationsCommands(t *testing.T) {
	t.Parallel()
	// The demo knobs belong to serve only: not flags, not configuration keys.
	for _, args := range [][]string{{"version", "--help"}, {"config", "print", "--help"}} {
		r := run(t, nil, args...)
		require.Equal(t, 0, r.code, r.stderr)
		assert.NotContains(t, r.stdout, "demo", args)
	}
	assert.NotContains(t, printedConfig(t, nil), "demo.fail")
	r := run(t, []string{"SAMPLE_DEMO_FAIL=-1s"}, "version")
	assert.Equal(t, 0, r.code, r.stderr)
}
