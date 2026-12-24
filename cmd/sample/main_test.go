package main_test

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	sample "github.com/hongling2511/corekit/cmd/sample"
	"github.com/hongling2511/corekit/testkit"
)

var binaries testkit.Binaries

// sampleBinary builds the sample once with go build, without -ldflags (and
// with -race when the tests run with it), so the tests exercise what an
// operator would run.
func sampleBinary(t *testing.T) string {
	t.Helper()
	return binaries.Build(t.Context(), t, ".")
}

// TestMain terminates the database servers the tests share
// (sample.DBServers) once they have run.
//
// The tests run in parallel (t.Parallel), each on a database and sample
// process of its own, except those that run alone, before the parallel
// ones:
//   - those that hold the sample to a time bound (a readiness or request
//     timeout, a drain window, a shutdown deadline, a job's run times
//     within a window), so load does not break the bound;
//   - those that stop a server to simulate an outage, so no container
//     another test starts meanwhile takes over its freed port.
func TestMain(m *testing.M) {
	code := m.Run()
	for driver, s := range sample.DBServers {
		if err := s.Terminate(context.Background()); err != nil {
			fmt.Fprintf(os.Stderr, "terminate the shared %s server: %v\n", driver, err)
		}
	}
	_ = binaries.Close(context.Background())
	os.Exit(code)
}

type result struct {
	code           int
	stdout, stderr string
}

// run executes the sample binary with args and a clean environment plus env.
func run(t *testing.T, env []string, args ...string) result {
	t.Helper()
	r := testkit.Run(t.Context(), t, sampleBinary(t), env, args...)
	return result{code: r.Code, stdout: r.Stdout, stderr: r.Stderr}
}

func TestVersionPrintsEmbeddedBuildInfo(t *testing.T) {
	t.Parallel()
	r := run(t, nil, "version")

	require.Equal(t, 0, r.code, r.stderr)
	// The independent source of truth is the toolchain's own reading of the
	// build information embedded in the binary.
	embedded := goVersionM(t)
	assert.Contains(t, r.stdout, "version: "+embedded["mod"][1]+"\n")
	assert.Contains(t, r.stdout, "path: github.com/hongling2511/corekit/cmd/sample\n")
	assert.Contains(t, r.stdout, "module: github.com/hongling2511/corekit\n")
	assert.Contains(t, r.stdout, "go: "+runtime.Version()+"\n")
	// VCS data is stamped by go build in a regular clone (as in CI) but not in
	// a linked git worktree; either way the output must match the binary.
	assert.Contains(t, r.stdout, "revision: "+embedded["vcs.revision"][0]+"\n")
	assert.Contains(t, r.stdout, "time: "+embedded["vcs.time"][0]+"\n")
	if os.Getenv("CI") == "true" {
		// GitHub Actions builds from a regular clone, so VCS data must be there.
		assert.Regexp(t, `(?m)^revision: [0-9a-f]{40}$`, r.stdout)
		assert.Regexp(t, `(?m)^version: v\d+\.\d+\.\d+\S*$`, r.stdout)
	}
	t.Logf("version output:\n%s", r.stdout)
}

// goVersionM returns the build information `go version -m` reports for the
// sample binary, keyed by the first field ("mod", "dep") or by build setting.
func goVersionM(t *testing.T) map[string][]string {
	t.Helper()
	out, err := exec.Command("go", "version", "-m", sampleBinary(t)).Output()
	require.NoError(t, err)
	info := map[string][]string{"vcs.revision": {""}, "vcs.time": {""}}
	for _, line := range strings.Split(string(out), "\n") {
		fields := strings.Fields(line)
		switch {
		case len(fields) >= 2 && fields[0] == "build":
			if k, v, ok := strings.Cut(fields[1], "="); ok {
				info[k] = []string{v}
			}
		case len(fields) >= 2:
			info[fields[0]] = fields[1:]
		}
	}
	return info
}

// printedConfig runs `config print` and decodes its stdout, which must hold
// nothing but the configuration.
func printedConfig(t *testing.T, env []string, args ...string) map[string]any {
	t.Helper()
	r := run(t, env, append([]string{"config", "print"}, args...)...)
	require.Equal(t, 0, r.code, r.stderr)
	var got map[string]any
	require.NoError(t, json.Unmarshal([]byte(r.stdout), &got), r.stdout)
	return got
}

func TestConfigPrintShowsEffectiveConfig(t *testing.T) {
	t.Parallel()
	got := printedConfig(t, nil)

	assert.Equal(t, map[string]any{
		"log.level":  "info",
		"log.format": "json",
		"log.output": "stdout",
		// time.Duration prints as its underlying nanoseconds.
		"shutdown.drain_window":   float64(0),
		"shutdown.timeout":        float64(30 * time.Second),
		"http.addr":               ":8080",
		"http.read_timeout":       float64(30 * time.Second),
		"http.write_timeout":      float64(30 * time.Second),
		"http.idle_timeout":       float64(120 * time.Second),
		"http.tls.cert_file":      "",
		"http.tls.key_file":       "",
		"grpc.addr":               "", // no gRPC server
		"admin.addr":              ":8081",
		"admin.pprof":             true,
		"admin.readiness_timeout": float64(time.Second),
		"tracing.endpoint":        "",
		"db.driver":               "mysql", // the default database stays MySQL
		"db.dsn":                  "",
		"db.max_open_conns":       float64(100),
		"db.max_idle_conns":       float64(10),
		"db.conn_max_lifetime":    float64(time.Hour),
		"db.conn_max_idle_time":   float64(10 * time.Minute),
		"db.slow_threshold":       float64(200 * time.Millisecond),
		"redis.addr":              "",
		"redis.password":          "",
		"redis.db":                float64(0),
		"redis.pool_size":         float64(0),
		"worker.concurrency":      float64(10),
		"worker.max_retry":        float64(5),
		"worker.retry_delay":      float64(time.Second),
		"worker.timeout":          float64(10 * time.Minute),
		"with_worker":             false,
		"cron.timeout":            float64(time.Minute),
		"cron.jobs":               map[string]any{}, // no job overridden
		"with_cron":               false,
		"token":                   "",
		"labels":                  nil,
		// No optional middleware is enabled; the built-ins' parameters have defaults.
		"middleware.enabled":                []any{},
		"middleware.cors.allow_origins":     []any{},
		"middleware.cors.allow_methods":     []any{"GET", "POST", "PUT", "PATCH", "DELETE", "HEAD"},
		"middleware.cors.allow_headers":     []any{"Content-Type", "Authorization", "traceparent"},
		"middleware.cors.expose_headers":    []any{"X-Trace-Id"},
		"middleware.cors.allow_credentials": false,
		"middleware.cors.max_age":           float64(0),
		"middleware.timeout.duration":       float64(30 * time.Second),
		"middleware.ratelimit.rate":         float64(100),
		"middleware.ratelimit.burst":        float64(100),
		// Requests authenticate by their Authorization scheme once the auth middleware is on.
		"auth.strategy":           "auto",
		"auth.jwt.key":            "",
		"auth.jwt.ttl":            float64(time.Hour),
		"auth.jwt.refresh_window": float64(24 * time.Hour),
		"auth.hmac.max_skew":      float64(5 * time.Minute),
		"authz.model":             "", // the built-in role-based model
		"authz.reload_interval":   float64(time.Minute),
	}, got)
}

// writeConfig writes body to a temporary sample.yaml and returns its path.
func writeConfig(t *testing.T, body string) string {
	t.Helper()
	file := filepath.Join(t.TempDir(), "sample.yaml")
	require.NoError(t, os.WriteFile(file, []byte(body), 0o600))
	return file
}

func TestConfigPrintMapField(t *testing.T) {
	t.Parallel()
	t.Run("explicit null exits non-zero naming the key", func(t *testing.T) {
		r := run(t, nil, "config", "print", "--config", writeConfig(t, "labels: null\n"))

		assert.NotEqual(t, 0, r.code)
		assert.Contains(t, r.stderr, "key labels: expected a mapping, got null")
		assert.Empty(t, r.stdout, "the subcommand must not run")
	})
	t.Run("empty mapping prints as empty", func(t *testing.T) {
		got := printedConfig(t, nil, "--config", writeConfig(t, "labels: {}\n"))

		assert.Equal(t, map[string]any{}, got["labels"])
	})
	t.Run("mapping prints its entries", func(t *testing.T) {
		got := printedConfig(t, nil, "--config", writeConfig(t, "labels: {team: core}\n"))

		assert.Equal(t, map[string]any{"team": "core"}, got["labels"])
	})
	t.Run("absent key prints as null", func(t *testing.T) {
		got := printedConfig(t, nil, "--config", writeConfig(t, "token: x\n"))

		assert.Contains(t, got, "labels")
		assert.Nil(t, got["labels"])
	})
}

func TestOpsCommandsLogStartupToStderr(t *testing.T) {
	t.Parallel()
	// Operations subcommands keep stdout for their result, whatever
	// log.output says, so scripts can parse it.
	for _, output := range []string{"stdout", "stderr"} {
		t.Run("config print with log.output="+output, func(t *testing.T) {
			r := run(t, nil, "config", "print", "--log.output="+output)

			require.Equal(t, 0, r.code, r.stderr)
			dec := json.NewDecoder(strings.NewReader(r.stdout))
			var cfg map[string]any
			require.NoError(t, dec.Decode(&cfg), r.stdout)
			assert.False(t, dec.More(), "stdout holds only the configuration: %q", r.stdout)
			assert.Equal(t, output, cfg["log.output"])
			assert.Contains(t, r.stderr, `"msg":"starting"`)
		})
		t.Run("version with log.output="+output, func(t *testing.T) {
			r := run(t, nil, "version", "--log.output="+output)

			require.Equal(t, 0, r.code, r.stderr)
			assert.True(t, strings.HasPrefix(r.stdout, "version: "), r.stdout)
			assert.NotContains(t, r.stdout, "starting")
			assert.Contains(t, r.stderr, `"msg":"starting"`)
		})
	}
}

func TestConfigPrecedence(t *testing.T) {
	t.Parallel()
	file := filepath.Join(t.TempDir(), "sample.yaml")
	require.NoError(t, os.WriteFile(file, []byte("log:\n  level: warn\n"), 0o600))
	tests := []struct {
		desc string
		env  []string
		args []string
		want string
	}{
		{desc: "default", want: "info"},
		{desc: "file beats default", args: []string{"--config", file}, want: "warn"},
		{desc: "env beats file", env: []string{"SAMPLE_LOG_LEVEL=error"}, args: []string{"--config", file}, want: "error"},
		{
			desc: "flag beats env", env: []string{"SAMPLE_LOG_LEVEL=error"},
			args: []string{"--config", file, "--log.level=debug"}, want: "debug",
		},
	}
	for _, tt := range tests {
		t.Run(tt.desc, func(t *testing.T) {
			assert.Equal(t, tt.want, printedConfig(t, tt.env, tt.args...)["log.level"])
		})
	}
}

func TestInvalidConfigExitsNonZeroNamingTheKey(t *testing.T) {
	t.Parallel()
	tests := []struct {
		desc string
		env  []string
		args []string
		want string
	}{
		{desc: "bad flag value", args: []string{"--log.level=loud"}, want: "log.level"},
		{desc: "bad env value", env: []string{"SAMPLE_LOG_FORMAT=xml"}, want: "log.format"},
		{desc: "missing config file", args: []string{"--config", "/nonexistent/sample.yaml"}, want: "/nonexistent/sample.yaml"},
	}
	for _, tt := range tests {
		t.Run(tt.desc, func(t *testing.T) {
			r := run(t, tt.env, append([]string{"version"}, tt.args...)...)

			assert.NotEqual(t, 0, r.code)
			assert.Contains(t, r.stderr, tt.want)
			assert.Empty(t, r.stdout, "the subcommand must not run")
		})
	}
}

// The options object forwards nothing to its blocks; the start-up pipeline
// validates each of them.
func TestEveryOptionsBlockIsValidatedAtStartup(t *testing.T) {
	t.Parallel()
	for _, arg := range []string{
		`--log.level=loud`, `--shutdown.timeout=0s`, `--http.addr=`, `--middleware.enabled=,`,
		`--admin.addr=`, `--tracing.endpoint=ftp://x`, `--db.driver=sqlite`, `--redis.db=-1`,
	} {
		t.Run(arg, func(t *testing.T) {
			r := run(t, nil, "version", arg)

			assert.NotEqual(t, 0, r.code)
			key, _, _ := strings.Cut(strings.TrimPrefix(arg, "--"), "=")
			assert.Contains(t, r.stderr, "invalid config: "+key+": ")
			assert.Empty(t, r.stdout, "the subcommand must not run")
		})
	}
}

func TestCompleteRunsBeforeValidate(t *testing.T) {
	t.Parallel()
	// log.Options.Complete lower-cases the format; Validate only accepts
	// lower case, so this passes only if Complete ran first.
	got := printedConfig(t, nil, "--log.format=TEXT")

	assert.Equal(t, "text", got["log.format"])
}

func TestStartupLogsVersionAndRedactedConfig(t *testing.T) {
	t.Parallel()
	r := run(t, []string{"SAMPLE_TOKEN=s3cr3t-token"}, "version")

	require.Equal(t, 0, r.code, r.stderr)
	assert.NotContains(t, r.stdout+r.stderr, "s3cr3t-token")
	line, _, _ := strings.Cut(r.stderr, "\n")
	var entry struct {
		Level   string         `json:"level"`
		Msg     string         `json:"msg"`
		Version string         `json:"version"`
		Config  map[string]any `json:"config"`
	}
	require.NoError(t, json.Unmarshal([]byte(line), &entry), "first stderr line is the JSON start-up log: %q", line)
	assert.Equal(t, "INFO", entry.Level)
	assert.Equal(t, "starting", entry.Msg)
	assert.Equal(t, goVersionM(t)["mod"][1], entry.Version)
	assert.Equal(t, "******", entry.Config["token"])
	assert.Equal(t, "info", entry.Config["log.level"])
}

func TestLogFormatAndLevel(t *testing.T) {
	t.Parallel()
	t.Run("text format", func(t *testing.T) {
		r := run(t, nil, "version", "--log.format=text")

		require.Equal(t, 0, r.code, r.stderr)
		assert.Regexp(t, `(?m)^time=\S+ level=INFO msg=starting app=sample`, r.stderr)
	})
	t.Run("level above info suppresses the start-up log", func(t *testing.T) {
		r := run(t, nil, "version", "--log.level=warn")

		require.Equal(t, 0, r.code, r.stderr)
		assert.Empty(t, r.stderr)
	})
}

func TestUnknownConfigFileKeyExitsNonZero(t *testing.T) {
	t.Parallel()
	tests := []struct{ file, want string }{
		{"log:\n  leve1: error\n", "log.leve1"},
		{"log:\n  leve1: {}\n", "log.leve1"},
		{"bogus: {}\n", "bogus"},
		{"log.level.typo: debug\n", "log.level.typo"},
		{"log.leve1: debug\n", "log.leve1"},
	}
	for _, tt := range tests {
		t.Run(tt.want+" in "+strings.TrimSpace(tt.file), func(t *testing.T) {
			file := filepath.Join(t.TempDir(), "sample.yaml")
			require.NoError(t, os.WriteFile(file, []byte(tt.file), 0o600))

			r := run(t, nil, "version", "--config", file)

			assert.NotEqual(t, 0, r.code)
			assert.Contains(t, r.stderr, tt.want)
			assert.Empty(t, r.stdout, "the subcommand must not run")
		})
	}
}

func TestEmptyEnvOverridesConfigFile(t *testing.T) {
	t.Parallel()
	file := filepath.Join(t.TempDir(), "sample.yaml")
	require.NoError(t, os.WriteFile(file, []byte("token: from-file\n"), 0o600))

	got := printedConfig(t, []string{"SAMPLE_TOKEN="}, "--config", file)

	assert.Equal(t, "", got["token"])
}

func TestErrcodesExportsMarkdown(t *testing.T) {
	t.Parallel()
	r := run(t, nil, "errcodes")

	require.Equal(t, 0, r.code, r.stderr)
	assert.True(t, strings.HasPrefix(r.stdout, "# Error codes\n"), r.stdout)
	assert.Contains(t, r.stdout, "| Code | HTTP status | gRPC code | Message |\n")
	// A library code and the sample's own business code.
	assert.Contains(t, r.stdout, "| 100001 | 500 | 13 | internal error |\n")
	assert.Contains(t, r.stdout, "| 110001 | 404 | 5 | user not found |\n")
	assert.Less(t, strings.Index(r.stdout, "| 100001 "), strings.Index(r.stdout, "| 110001 "), "rows are sorted by code")
	assert.NotContains(t, r.stdout, "starting", "the start-up log goes to stderr")
	assert.Contains(t, r.stderr, `"msg":"starting"`)
}

func TestErrcodesDocIsUpToDate(t *testing.T) {
	t.Parallel()
	r := run(t, nil, "errcodes")
	require.Equal(t, 0, r.code, r.stderr)

	doc, err := os.ReadFile("../../docs/errcodes.md")
	require.NoError(t, err)

	assert.Equal(t, string(doc), r.stdout, "docs/errcodes.md is stale; run `make gen` and commit the result")
}

// genErrcodes runs the script behind `make gen` with extra environment,
// writing the error code document to out.
func genErrcodes(t *testing.T, out string, env ...string) error {
	t.Helper()
	// Read the script so go test re-runs this test when it changes.
	_, err := os.ReadFile("../../scripts/gen-errcodes.sh")
	require.NoError(t, err)
	cmd := exec.Command("sh", "../../scripts/gen-errcodes.sh", out)
	cmd.Env = append(os.Environ(), env...)
	cmd.Stderr = os.Stderr
	return cmd.Run()
}

func TestGenErrcodesReplacesDocOnlyOnSuccess(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	out := filepath.Join(dir, "errcodes.md")
	require.NoError(t, os.WriteFile(out, []byte("previous document\n"), 0o644))

	t.Run("a failed run keeps the previous document", func(t *testing.T) {
		require.Error(t, genErrcodes(t, out, "SAMPLE_LOG_FORMAT=bad-format"))

		got, err := os.ReadFile(out)
		require.NoError(t, err)
		assert.Equal(t, "previous document\n", string(got))
		entries, err := os.ReadDir(dir)
		require.NoError(t, err)
		assert.Len(t, entries, 1, "no temporary file is left behind")
	})
	t.Run("a successful run replaces it with the export", func(t *testing.T) {
		require.NoError(t, genErrcodes(t, out))

		got, err := os.ReadFile(out)
		require.NoError(t, err)
		assert.Equal(t, run(t, nil, "errcodes").stdout, string(got))
		info, err := os.Stat(out)
		require.NoError(t, err)
		assert.Equal(t, os.FileMode(0o644), info.Mode().Perm())
		entries, err := os.ReadDir(dir)
		require.NoError(t, err)
		assert.Len(t, entries, 1, "no temporary file is left behind")
	})
}
