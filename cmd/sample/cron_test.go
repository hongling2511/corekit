package main_test

import (
	"context"
	"database/sql"
	"net/http"
	"slices"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/hongling2511/corekit/testkit"
)

// startCron brings a fresh database to the latest version, then starts
// `sample cron` on it and on the Redis at redisAddr, its management server on
// a random local port, with args and a clean environment plus env.
func startCron(t *testing.T, redisAddr string, env []string, args ...string) *serving {
	t.Helper()
	return startCronOn(t, migratedDatabase(t), redisAddr, env, args...)
}

// startCronOn starts `sample cron` on the database dsn names.
func startCronOn(t *testing.T, dsn, redisAddr string, env []string, args ...string) *serving {
	t.Helper()
	args = append([]string{"cron", "--admin.addr=127.0.0.1:0", "--db.dsn=" + dsn, "--redis.addr=" + redisAddr}, args...)
	return &serving{testkit.Start(t.Context(), t, sampleBinary(t), env, args...)}
}

// waitJob reads log lines until one has msg and names job, and returns it.
func (s *serving) waitJob(t *testing.T, msg, job string) testkit.Line {
	t.Helper()
	return s.WaitFor(t.Context(), t, func(l testkit.Line) bool {
		return l.String("msg") == msg && l.String("job") == job
	})
}

func TestCronRunsTheSchedulerAsAComponentAndStopsOnSignal(t *testing.T) {
	t.Parallel()
	srv := testkit.StartRedis(t.Context(), t)
	s := startCron(t, srv.Addr(), nil)
	scheduled := s.waitJob(t, "cron job scheduled", "cleanup_expired_secrets")
	assert.Equal(t, "0 * * * *", scheduled.String("spec"), "the job's own expression")

	require.NoError(t, s.Signal(t.Context(), syscall.SIGTERM))
	code, events := s.exit(t)

	assert.Equal(t, 0, code, s.Stderr())
	assert.Equal(t, []string{
		"component starting tracing",
		"component starting admin",
		"component starting cron",
		"component stopping cron",
		"component stopped cron",
		"component stopping admin",
		"component stopped admin",
		"component stopping tracing",
		"component stopped tracing",
	}, events)
}

func TestCronNeedsRedis(t *testing.T) {
	t.Parallel()
	r := run(t, nil, "cron", "--db.dsn="+migratedDatabase(t))

	assert.NotEqual(t, 0, r.code)
	assert.Contains(t, r.stderr, "redis.addr")
}

// everySecond is a configuration file that runs the job name every second.
func everySecond(t *testing.T, name string) string {
	t.Helper()
	return writeConfig(t, "cron:\n  jobs:\n    "+name+":\n      spec: \"* * * * * *\"\n")
}

// execSQL runs statements on the database of d that dsn names.
func execSQL(t *testing.T, d *driver, dsn string, statements ...string) {
	t.Helper()
	conn, err := sql.Open(d.sqlDriver, dsn)
	require.NoError(t, err)
	defer func() { _ = conn.Close() }()
	for _, s := range statements {
		_, err := conn.ExecContext(context.Background(), s)
		require.NoError(t, err, s)
	}
}

func TestTheCleanupJobDeletesExpiredSecretsAndEachRunIsLoggedAndMeasured(t *testing.T) {
	t.Parallel()
	forEachDriver(t, testTheCleanupJobDeletesExpiredSecretsAndEachRunIsLoggedAndMeasured)
}

func testTheCleanupJobDeletesExpiredSecretsAndEachRunIsLoggedAndMeasured(t *testing.T, d *driver) {
	srv := testkit.StartRedis(t.Context(), t)
	dsn := d.migratedDatabase(t)
	execSQL(t, d, dsn,
		"INSERT INTO users (id, name) VALUES (1, 'ada')",
		"INSERT INTO secrets (user_id, name, expires_at) VALUES (1, 'expired', '2000-01-01'), (1, 'later', '2999-01-01'), (1, 'never', NULL)",
	)
	s := startCronOn(t, dsn, srv.Addr(), nil, append(d.args(dsn), "--config", everySecond(t, "cleanup_expired_secrets"))...)

	scheduled := s.waitJob(t, "cron job scheduled", "cleanup_expired_secrets")
	finished := s.waitJob(t, "cron job finished", "cleanup_expired_secrets")
	deleted := s.WaitFor(t.Context(), t, func(l testkit.Line) bool { return l.String("msg") == "expired secrets deleted" })

	assert.Equal(t, "* * * * * *", scheduled.String("spec"), "the configuration's expression")
	assert.Equal(t, "ok", finished.String("result"), finished.Raw)
	assert.NotEmpty(t, finished.String("trace_id"), finished.Raw)
	assert.NotEmpty(t, finished.String("tick"), finished.Raw)
	assert.Contains(t, finished.Fields, "duration", finished.Raw)
	assert.Equal(t, finished.String("trace_id"), deleted.String("trace_id"), "the job logs with the run's trace ID")
	assert.InDelta(t, 1, deleted.Fields["count"], 0, deleted.Raw)
	assert.Equal(t, "2", d.query(t, dsn, "SELECT COUNT(*) FROM secrets"))
	assert.Equal(t, "2", d.query(t, dsn, "SELECT COUNT(*) FROM secrets WHERE name IN ('later', 'never')"))
	series := scrape(t, s.listening(t, "admin server listening"))
	assert.GreaterOrEqual(t, series[`cron_job_runs_total{job="cleanup_expired_secrets",result="ok"}`], 1.0)
	assert.GreaterOrEqual(t, series[`cron_job_duration_seconds_count{job="cleanup_expired_secrets",result="ok"}`], 1.0)
}

// ticks returns the run times of job that s logged msg for, in log order.
func (s *serving) ticks(job, msg string) []string {
	var ticks []string
	for _, l := range s.Seen() {
		if l.String("msg") == msg && l.String("job") == job {
			ticks = append(ticks, l.String("tick"))
		}
	}
	return ticks
}

func TestTwoReplicasRunEachTickOfAJobOnce(t *testing.T) {
	srv := testkit.StartRedis(t.Context(), t)
	dsn := migratedDatabase(t)
	config := everySecond(t, "cleanup_expired_secrets")
	a := startCronOn(t, dsn, srv.Addr(), nil, "--config", config, "--log.level=debug")
	b := startCronOn(t, dsn, srv.Addr(), nil, "--config", config, "--log.level=debug")
	a.waitJob(t, "cron job scheduled", "cleanup_expired_secrets")
	b.waitJob(t, "cron job scheduled", "cleanup_expired_secrets")

	time.Sleep(3500 * time.Millisecond) // both replicas meet at least three run times
	for _, s := range []*serving{a, b} {
		require.NoError(t, s.Signal(t.Context(), syscall.SIGTERM))
		code, _ := s.exit(t)
		require.Equal(t, 0, code, s.Stderr())
	}

	ranA, ranB := a.ticks("cleanup_expired_secrets", "cron job started"), b.ticks("cleanup_expired_secrets", "cron job started")
	skippedA, skippedB := a.ticks("cleanup_expired_secrets", "cron job skipped"), b.ticks("cleanup_expired_secrets", "cron job skipped")
	ran := append(slices.Clone(ranA), ranB...)
	slices.Sort(ran)
	assert.GreaterOrEqual(t, len(ran), 3, "a run per run time")
	assert.Len(t, slices.Compact(slices.Clone(ran)), len(ran), "no run time ran twice: a %v, b %v", ranA, ranB)
	// The replicas contended for the run times: each one either replica ran,
	// the other skipped, both having been up.
	contended := 0
	for _, tick := range ran {
		if slices.Contains(skippedA, tick) || slices.Contains(skippedB, tick) {
			contended++
		}
	}
	assert.GreaterOrEqual(t, contended, 2, "skipped: a %v, b %v", skippedA, skippedB)
}

func TestTheConfigurationDisablesAJobByName(t *testing.T) {
	srv := testkit.StartRedis(t.Context(), t)
	config := writeConfig(t, "cron:\n  jobs:\n    cleanup_expired_secrets:\n      spec: \"* * * * * *\"\n      disabled: true\n")
	s := startCron(t, srv.Addr(), nil, "--config", config)
	s.waitJob(t, "cron job disabled", "cleanup_expired_secrets")
	s.waitFor(t, "component starting", "cron")

	time.Sleep(1500 * time.Millisecond) // past a run time of the expression
	require.NoError(t, s.Signal(t.Context(), syscall.SIGTERM))
	code, _ := s.exit(t)

	require.Equal(t, 0, code, s.Stderr())
	assert.Empty(t, s.ticks("cleanup_expired_secrets", "cron job scheduled"))
	assert.Empty(t, s.ticks("cleanup_expired_secrets", "cron job started"))
}

func TestEverySubcommandRejectsAnOverrideOfNoJobOrWithAnInvalidExpression(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ config, want string }{
		{"cron:\n  jobs:\n    nosuch:\n      disabled: true\n", "cron.jobs.nosuch: no such job"},
		{"cron:\n  jobs:\n    cleanup_expired_secrets:\n      spec: \"every day\"\n", "cron.jobs.cleanup_expired_secrets.spec: invalid value"},
		{"cron:\n  jobs:\n    cleanup_expired_secrets:\n      sepc: \"* * * * *\"\n", "sepc"},
		{"cron:\n  jobs:\n    cleanup_expired_secrets:\n      spec: \"0 0 30 2 *\"\n", "no run time"}, // February 30th
		{"cron:\n  jobs:\n    cleanup_expired_secrets:\n      spec: \"@every -1h\"\n", "cron.jobs.cleanup_expired_secrets.spec: invalid value \"@every -1h\""},
		{"cron:\n  jobs:\n    cleanup_expired_secrets:\n      spec: \"@every 0s\"\n", "cron.jobs.cleanup_expired_secrets.spec: invalid value \"@every 0s\""},
		{"cron:\n  jobs:\n    cleanup_expired_secrets:\n      spec: \"@every 500ms\"\n", "cron.jobs.cleanup_expired_secrets.spec: invalid value \"@every 500ms\""},
		{"cron:\n  jobs:\n    cleanup_expired_secrets:\n      spec: \"CRON_TZ=UTC\"\n", "cron.jobs.cleanup_expired_secrets.spec: invalid value \"CRON_TZ=UTC\", want a cron expression with a run time (no expression after the time zone)"},
		{"cron:\n  jobs:\n    cleanup_expired_secrets:\n      spec: \"CRON_TZ=UTC @every -1h\"\n", "cron.jobs.cleanup_expired_secrets.spec: invalid value \"CRON_TZ=UTC @every -1h\""},
		{"cron:\n  jobs:\n    cleanup_expired_secrets:\n      spec: \"TZ=UTC @every 1500ms\"\n", "cron.jobs.cleanup_expired_secrets.spec: invalid value \"TZ=UTC @every 1500ms\""},
	} {
		t.Run(tc.want, func(t *testing.T) {
			config := writeConfig(t, tc.config)
			for _, args := range [][]string{
				{"config", "print"},
				{"cron", "--db.dsn=u:p@tcp(127.0.0.1:1)/none", "--redis.addr=127.0.0.1:1"},
				{"serve", "--db.dsn=u:p@tcp(127.0.0.1:1)/none"},
			} {
				r := run(t, nil, append(args, "--config", config)...)

				assert.NotEqual(t, 0, r.code, args)
				assert.Contains(t, r.stderr, tc.want, args)
				assert.NotContains(t, r.stdout+r.stderr, `"msg":"starting"`, "rejected before the start-up log: %v", args)
			}
		})
	}
}

// demoJobs adds the demo jobs, each run every second: demo_panic panics and
// demo_sleep takes 1.5s, ignoring its context.
var demoJobs = []string{"SAMPLE_DEMO_JOBS=true"}

func TestAPanickingJobIsRecoveredAndTheSchedulerGoesOn(t *testing.T) {
	t.Parallel()
	srv := testkit.StartRedis(t.Context(), t)
	s := startCron(t, srv.Addr(), demoJobs)

	first := s.waitJob(t, "cron job finished", "demo_panic")
	second := s.waitJob(t, "cron job finished", "demo_panic")
	other := s.waitJob(t, "cron job finished", "demo_sleep")

	assert.Equal(t, "ERROR", first.String("level"), first.Raw)
	assert.Equal(t, "panic", first.String("result"), first.Raw)
	assert.Equal(t, "demo panic", first.String("panic"), first.Raw)
	assert.Contains(t, first.String("stack"), "cron", first.Raw)
	assert.NotEmpty(t, first.String("trace_id"), first.Raw)
	assert.NotEqual(t, first.String("tick"), second.String("tick"), "the job runs again at its next run time")
	assert.Equal(t, "ok", other.String("result"), "the other jobs run on: %s", other.Raw)
	assert.GreaterOrEqual(t, scrape(t, s.listening(t, "admin server listening"))[`cron_job_runs_total{job="demo_panic",result="panic"}`], 2.0)
}

func TestARunPastTheTimeoutIsCutShort(t *testing.T) {
	srv := testkit.StartRedis(t.Context(), t)
	s := startCron(t, srv.Addr(), demoJobs, "--cron.timeout=200ms")

	l := s.waitJob(t, "cron job finished", "demo_sleep")

	assert.Equal(t, "timeout", l.String("result"), l.Raw)
	assert.Equal(t, "ERROR", l.String("level"), l.Raw)
	took, ok := l.Fields["duration"].(float64)
	require.True(t, ok, l.Raw)
	assert.Less(t, time.Duration(took), time.Second, "ended by the 200ms timeout, not the job's 1.5s")
	assert.GreaterOrEqual(t, scrape(t, s.listening(t, "admin server listening"))[`cron_job_runs_total{job="demo_sleep",result="timeout"}`], 1.0)
	// The abandoned run goes on; the next run time does not start a second one beside it.
	skipped := s.waitJob(t, "cron job skipped", "demo_sleep")
	assert.Equal(t, "the previous run is still going", skipped.String("reason"), skipped.Raw)
}

func TestStoppingTheSchedulerLetsTheRunInProgressFinish(t *testing.T) {
	srv := testkit.StartRedis(t.Context(), t)
	s := startCron(t, srv.Addr(), demoJobs)
	started := s.waitJob(t, "cron job started", "demo_sleep")

	require.NoError(t, s.Signal(t.Context(), syscall.SIGTERM))
	code, _ := s.exit(t)

	require.Equal(t, 0, code, s.Stderr())
	finished, stopped := -1, -1
	for i, l := range s.Seen() {
		switch {
		case l.String("msg") == "cron job finished" && l.String("job") == "demo_sleep" && l.String("tick") == started.String("tick"):
			finished = i
			assert.Equal(t, "ok", l.String("result"), l.Raw)
		case l.String("msg") == "component stopped" && l.String("component") == "cron":
			stopped = i
		}
	}
	require.NotEqual(t, -1, finished, "the run in progress finished")
	assert.Less(t, finished, stopped, "before the scheduler stopped")
}

func TestServeRunsTheAPIAndTheSchedulerInOneProcess(t *testing.T) {
	t.Parallel()
	srv := testkit.StartRedis(t.Context(), t)
	s, base := startHTTP(t, nil, "--redis.addr="+srv.Addr(), "--with_cron", "--config", everySecond(t, "cleanup_expired_secrets"))

	finished := s.waitJob(t, "cron job finished", "cleanup_expired_secrets")
	testkit.AssertOK(t, request(t, http.MethodGet, base+"/users", ""), nil)
	require.NoError(t, s.Signal(t.Context(), syscall.SIGTERM))
	code, events := s.exit(t)

	assert.Equal(t, "ok", finished.String("result"), finished.Raw)
	assert.Equal(t, 0, code, s.Stderr())
	assert.Equal(t, []string{
		"component starting tracing",
		"component starting admin",
		"component starting http",
		"component starting cron",
		"component starting second",
		"component starting drain",
		"component stopping drain",
		"component stopped drain",
		"component stopping second",
		"component stopped second",
		"component stopping cron",
		"component stopped cron",
		"component stopping http",
		"component stopped http",
		"component stopping admin",
		"component stopped admin",
		"component stopping tracing",
		"component stopped tracing",
	}, events)
}

func TestServeWithCronNeedsRedis(t *testing.T) {
	t.Parallel()
	r := run(t, nil, "serve", "--with_cron", "--db.dsn=u:p@tcp(127.0.0.1:1)/none")

	assert.NotEqual(t, 0, r.code)
	assert.Contains(t, r.stderr, "redis.addr")
}

// expireTTLKeys makes every key of srv that has a time to live expire now,
// as if that time had passed; keys without one stay.
func expireTTLKeys(t *testing.T, srv *testkit.Redis) {
	t.Helper()
	rdb := redisClient(t, srv)
	keys, err := rdb.Keys(t.Context(), "*").Result()
	require.NoError(t, err)
	for _, k := range keys {
		ttl, err := rdb.PTTL(t.Context(), k).Result()
		require.NoError(t, err)
		if ttl > 0 {
			require.NoError(t, rdb.PExpire(t.Context(), k, time.Millisecond).Err())
		}
	}
}

func TestAReplicaResumedAfterItsRunTimeRanElsewhereDoesNotRunItAgain(t *testing.T) {
	srv := testkit.StartRedis(t.Context(), t)
	dsn := migratedDatabase(t)
	config := everySecond(t, "cleanup_expired_secrets")
	a := startCronOn(t, dsn, srv.Addr(), nil, "--config", config)
	b := startCronOn(t, dsn, srv.Addr(), nil, "--config", config)
	a.waitJob(t, "cron job scheduled", "cleanup_expired_secrets")
	b.waitJob(t, "cron job scheduled", "cleanup_expired_secrets")

	// b is paused with a run time pending while a runs it and the next, and
	// every key with an expiry (as per-run-time locks would have) outlives
	// it; then b resumes.
	require.NoError(t, b.Signal(t.Context(), syscall.SIGSTOP))
	a.waitJob(t, "cron job finished", "cleanup_expired_secrets")
	a.waitJob(t, "cron job finished", "cleanup_expired_secrets")
	expireTTLKeys(t, srv)
	require.NoError(t, b.Signal(t.Context(), syscall.SIGCONT))
	time.Sleep(2500 * time.Millisecond) // b wakes for its stale run time, then meets the next ones
	for _, s := range []*serving{a, b} {
		require.NoError(t, s.Signal(t.Context(), syscall.SIGTERM))
		code, _ := s.exit(t)
		require.Equal(t, 0, code, s.Stderr())
	}

	ranA, ranB := a.ticks("cleanup_expired_secrets", "cron job started"), b.ticks("cleanup_expired_secrets", "cron job started")
	ran := append(slices.Clone(ranA), ranB...)
	slices.Sort(ran)
	assert.Len(t, slices.Compact(slices.Clone(ran)), len(ran), "no run time ran twice: a %v, b %v", ranA, ranB)
	assert.GreaterOrEqual(t, len(ran), 4, "the later run times still run")
}

func TestAnEveryIntervalRunsAtMultiplesOfTheIntervalSinceTheUnixEpoch(t *testing.T) {
	srv := testkit.StartRedis(t.Context(), t)
	// 7s, unlike a divisor of a day, also tells the Unix epoch from Go's
	// zero time: 62135596800s apart, 4 modulo 7.
	config := writeConfig(t, "cron:\n  jobs:\n    cleanup_expired_secrets:\n      spec: \"@every 7s\"\n")
	s := startCron(t, srv.Addr(), nil, "--config", config)
	s.waitJob(t, "cron job scheduled", "cleanup_expired_secrets")

	l := s.waitJob(t, "cron job started", "cleanup_expired_secrets") // within 7s

	tick, err := time.Parse(time.RFC3339Nano, l.String("tick"))
	require.NoError(t, err, l.Raw)
	assert.Zero(t, tick.Unix()%7, l.Raw)
	assert.Zero(t, tick.Nanosecond(), l.Raw)
}

func TestAClaimedRunTimeAheadOfTheClockIsReported(t *testing.T) {
	t.Parallel()
	// A replica whose clock jumped ahead claimed a run time far in the
	// future: the others skip the job until then, and say so loudly.
	srv := testkit.StartRedis(t.Context(), t)
	future := time.Now().Add(24 * time.Hour).Unix()
	require.NoError(t, redisClient(t, srv).Set(t.Context(), "cron:last:cleanup_expired_secrets", future, 0).Err())
	s := startCron(t, srv.Addr(), nil, "--config", everySecond(t, "cleanup_expired_secrets"))

	l := s.waitJob(t, "cron job skipped", "cleanup_expired_secrets")

	assert.Equal(t, "WARN", l.String("level"), l.Raw)
	assert.Contains(t, l.String("reason"), "ahead of this replica's clock", l.Raw)
	assert.InDelta(t, float64(future), l.Fields["claimed"], 0, l.Raw)
}

func TestARunThatEndsPastItsTimeoutWhileTheProcessWasSuspendedIsATimeout(t *testing.T) {
	srv := testkit.StartRedis(t.Context(), t)
	s := startCron(t, srv.Addr(), demoJobs, "--cron.timeout=200ms", "--config", writeConfig(t, "cron:\n  jobs:\n    demo_panic:\n      disabled: true\n"))
	started := s.waitJob(t, "cron job started", "demo_sleep")

	// Suspended past both the job's 1.5s and the 200ms timeout, the process
	// finds the run returned and the deadline passed at once when resumed.
	require.NoError(t, s.Signal(t.Context(), syscall.SIGSTOP))
	time.Sleep(2 * time.Second)
	require.NoError(t, s.Signal(t.Context(), syscall.SIGCONT))
	l := s.WaitFor(t.Context(), t, func(l testkit.Line) bool {
		return l.String("msg") == "cron job finished" && l.String("job") == "demo_sleep" && l.String("tick") == started.String("tick")
	})

	assert.Equal(t, "timeout", l.String("result"), l.Raw)
}

func TestServeRunsTheWorkerAndTheSchedulerInOneProcess(t *testing.T) {
	t.Parallel()
	srv := testkit.StartRedis(t.Context(), t)
	s, base := startHTTP(t, nil, "--redis.addr="+srv.Addr(), "--with_worker", "--with_cron", "--config", everySecond(t, "cleanup_expired_secrets"))
	ada := createUser(t, base, "ada")

	testkit.AssertOK(t, request(t, http.MethodPost, base+"/users/"+ada.ID+"/welcome", ""), nil)

	assert.Equal(t, ada.ID, taskLog(t, s.waitFor(t, "welcome message sent", "")).User)
	assert.Equal(t, "ok", s.waitJob(t, "cron job finished", "cleanup_expired_secrets").String("result"))
	require.NoError(t, s.Signal(t.Context(), syscall.SIGTERM))
	code, events := s.exit(t)
	require.Equal(t, 0, code, s.Stderr())
	assert.Equal(t, []string{
		"component starting tracing",
		"component starting admin",
		"component starting worker",
		"component starting http",
		"component starting cron",
		"component starting second",
		"component starting drain",
		"component stopping drain",
		"component stopped drain",
		"component stopping second",
		"component stopped second",
		"component stopping cron",
		"component stopped cron",
		"component stopping http",
		"component stopped http",
		"component stopping worker",
		"component stopped worker",
		"component stopping admin",
		"component stopped admin",
		"component stopping tracing",
		"component stopped tracing",
	}, events)
}

func TestTheWorkerAndTheSchedulerRunApartOnOneRedis(t *testing.T) {
	t.Parallel()
	srv := testkit.StartRedis(t.Context(), t)
	_, base := startHTTP(t, nil, "--redis.addr="+srv.Addr())
	w := startWorker(t, srv, nil)
	c := startCron(t, srv.Addr(), nil, "--config", everySecond(t, "cleanup_expired_secrets"))
	ada := createUser(t, base, "ada")

	testkit.AssertOK(t, request(t, http.MethodPost, base+"/users/"+ada.ID+"/welcome", ""), nil)

	assert.Equal(t, ada.ID, taskLog(t, w.waitFor(t, "welcome message sent", "")).User)
	assert.Equal(t, "ok", c.waitJob(t, "cron job finished", "cleanup_expired_secrets").String("result"))
}
