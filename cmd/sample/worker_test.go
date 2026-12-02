package main_test

import (
	"encoding/json"
	"maps"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/hongling2511/corekit/testkit"
)

// startWorker starts `sample worker` on Redis srv, its management port on a
// random local port, with args and a clean environment plus env, and returns
// it once it takes tasks.
func startWorker(t *testing.T, srv *testkit.Redis, env []string, args ...string) *serving {
	t.Helper()
	args = append([]string{"worker", "--admin.addr=127.0.0.1:0", "--redis.addr=" + srv.Addr()}, args...)
	w := &serving{testkit.Start(t.Context(), t, sampleBinary(t), env, args...)}
	w.waitFor(t, "task worker started", "")
	return w
}

// createUser creates a user named name through the sample at base.
func createUser(t *testing.T, base, name string) user {
	t.Helper()
	var u user
	testkit.AssertOK(t, request(t, http.MethodPost, base+"/users", `{"name":"`+name+`"}`), &u)
	return u
}

// taskLine is a log line of a task: what the sample's task handlers log and
// what the worker logs of each run.
type taskLine struct {
	logLine
	Task    string  `json:"task"`
	TaskID  string  `json:"task_id"`
	User    string  `json:"user"`
	Name    string  `json:"name"`
	Retried float64 `json:"retried"`
	Dead    bool    `json:"dead"`
	Error   string  `json:"error"`
}

func TestAWelcomeRequestReturnsAtOnceAndTheWorkerSendsIt(t *testing.T) {
	t.Parallel()
	srv := testkit.StartRedis(t.Context(), t)
	_, base := startHTTP(t, nil, "--redis.addr="+srv.Addr())
	w := startWorker(t, srv, nil)
	ada := createUser(t, base, "ada")

	var queued struct {
		TaskID string `json:"task_id"`
	}
	testkit.AssertOK(t, request(t, http.MethodPost, base+"/users/"+ada.ID+"/welcome", ""), &queued)

	require.NotEmpty(t, queued.TaskID)
	sent := w.waitFor(t, "welcome message sent", "")
	var l taskLine
	require.NoError(t, json.Unmarshal([]byte(sent.raw), &l))
	assert.Equal(t, ada.ID, l.User)
	assert.Equal(t, "ada", l.Name)
	done := w.waitFor(t, "task done", "")
	require.NoError(t, json.Unmarshal([]byte(done.raw), &l))
	assert.Equal(t, "user:welcome", l.Task)
	assert.Equal(t, queued.TaskID, l.TaskID)
}

func TestWelcomingAnUnknownUserQueuesNothing(t *testing.T) {
	t.Parallel()
	srv := testkit.StartRedis(t.Context(), t)
	_, base := startHTTP(t, nil, "--redis.addr="+srv.Addr())

	testkit.AssertFail(t, request(t, http.MethodPost, base+"/users/42/welcome", ""), http.StatusNotFound, 110001, "user not found")
}

// taskLog decodes a log line of a task.
func taskLog(t *testing.T, l logLine) taskLine {
	t.Helper()
	var tl taskLine
	require.NoError(t, json.Unmarshal([]byte(l.raw), &tl), l.raw)
	tl.logLine = l
	return tl
}

// waitForTask reads w's log lines until one has msg and the task ID id.
func waitForTask(t *testing.T, w *serving, msg, id string) taskLine {
	t.Helper()
	return taskLog(t, toLogLine(w.WaitFor(t.Context(), t, func(l testkit.Line) bool {
		return l.String("msg") == msg && l.String("task_id") == id
	})))
}

// waitForDemo reads w's log lines until one has msg and the demo ID id.
func waitForDemo(t *testing.T, w *serving, msg, id string) logLine {
	t.Helper()
	return toLogLine(w.WaitFor(t.Context(), t, func(l testkit.Line) bool {
		return l.String("msg") == msg && l.String("demo") == id
	}))
}

// queueDemo queues a demo task through the sample at base and returns its ID.
func queueDemo(t *testing.T, base, body string) string {
	t.Helper()
	var queued struct {
		TaskID string `json:"task_id"`
	}
	testkit.AssertOK(t, request(t, http.MethodPost, base+"/demo/tasks", body), &queued)
	require.NotEmpty(t, queued.TaskID)
	return queued.TaskID
}

// startQueue starts Redis, `sample serve` with the demo routes on it and
// `sample worker` with the demo task, and returns the API's base URL and the
// worker. args go to both.
func startQueue(t *testing.T, args ...string) (base string, w *serving) {
	t.Helper()
	srv := testkit.StartRedis(t.Context(), t)
	_, base = startHTTP(t, demoRoutes, append([]string{"--redis.addr=" + srv.Addr()}, args...)...)
	return base, startWorker(t, srv, demoRoutes, args...)
}

func TestTaskLogsCarryTheTraceIDOfTheRequestThatQueuedThem(t *testing.T) {
	t.Parallel()
	srv := testkit.StartRedis(t.Context(), t)
	_, base := startHTTP(t, nil, "--redis.addr="+srv.Addr())
	w := startWorker(t, srv, nil)
	ada := createUser(t, base, "ada")
	const traceID = "4bf92f3577b34da6a3ce929d0e0e4736"

	r := request(t, http.MethodPost, base+"/users/"+ada.ID+"/welcome", "", "traceparent", "00-"+traceID+"-00f067aa0ba902b7-01")

	require.Equal(t, traceID, r.Body.TraceID)
	assert.Equal(t, traceID, w.waitFor(t, "welcome message sent", "").TraceID)
	assert.Equal(t, traceID, w.waitFor(t, "task done", "").TraceID)
}

func TestAFailingTaskIsRetriedUntilItSucceeds(t *testing.T) {
	t.Parallel()
	base, w := startQueue(t, "--worker.retry_delay=10ms")

	id := queueDemo(t, base, `{"id":"flaky","fail":2}`)

	first := waitForTask(t, w, "task failed", id)
	assert.Equal(t, "demo task failure", first.Error)
	assert.False(t, first.Dead)
	assert.Equal(t, "ERROR", first.Level)
	assert.Equal(t, 1.0, waitForTask(t, w, "task failed", id).Retried)
	done := waitForTask(t, w, "task done", id)
	assert.Equal(t, 2.0, done.Retried)
}

// deadTasks lists the dead tasks through the sample at base.
func deadTasks(t *testing.T, base string) []map[string]any {
	t.Helper()
	var list struct {
		Items []map[string]any `json:"items"`
		Total int              `json:"total"`
	}
	testkit.AssertOK(t, request(t, http.MethodGet, base+"/tasks/dead", ""), &list)
	require.Len(t, list.Items, list.Total)
	return list.Items
}

func TestATaskWhoseRetriesRunOutGoesToTheDeadLetterQueue(t *testing.T) {
	t.Parallel()
	base, w := startQueue(t, "--worker.retry_delay=10ms", "--worker.max_retry=2")
	assert.Empty(t, deadTasks(t, base), "no task yet")

	id := queueDemo(t, base, `{"id":"doomed","fail":100}`)

	waitForTask(t, w, "task failed", id)
	waitForTask(t, w, "task failed", id)
	last := waitForTask(t, w, "task failed", id)
	assert.Equal(t, 2.0, last.Retried)
	assert.True(t, last.Dead, "the last retry failed")
	var dead []map[string]any
	require.Eventually(t, func() bool { dead = deadTasks(t, base); return len(dead) == 1 }, 5*time.Second, 50*time.Millisecond)
	// The anonymous listing shows what identifies the task, never its
	// payload or its error, which may hold personal or internal details.
	assert.ElementsMatch(t, []string{"id", "type", "retried", "failed_at"}, slices.Collect(maps.Keys(dead[0])))
	assert.Equal(t, id, dead[0]["id"])
	assert.Equal(t, "demo", dead[0]["type"])
	assert.Equal(t, 2.0, dead[0]["retried"])
	failedAt, err := time.Parse(time.RFC3339, dead[0]["failed_at"].(string))
	require.NoError(t, err)
	assert.WithinDuration(t, time.Now(), failedAt, time.Minute)
	// It is not run again.
	time.Sleep(1500 * time.Millisecond)
	assert.Len(t, slices.DeleteFunc(w.seen(), func(l logLine) bool { return l.Msg != "demo task started" }), 3)
}

func TestADelayedTaskRunsOnlyAfterItsDelay(t *testing.T) {
	base, w := startQueue(t)

	queued := time.Now()
	id := queueDemo(t, base, `{"id":"later","delay":"2s"}`)
	answered := time.Since(queued)

	waitForTask(t, w, "task done", id)
	assert.Less(t, answered, time.Second, "the request does not wait for the task")
	assert.GreaterOrEqual(t, time.Since(queued), 2*time.Second)
}

func TestARunPastItsTimeoutFails(t *testing.T) {
	base, w := startQueue(t, "--worker.max_retry=0")

	began := time.Now()
	id := queueDemo(t, base, `{"id":"slow","sleep":"10s","timeout":"300ms"}`) // rounded up to 1s

	failed := waitForTask(t, w, "task failed", id)
	assert.Equal(t, "context deadline exceeded", failed.Error)
	assert.True(t, failed.Dead)
	assert.Less(t, time.Since(began), 5*time.Second)
}

func TestTheWorkerTimeoutBoundsEveryRun(t *testing.T) {
	t.Parallel()
	base, w := startQueue(t, "--worker.max_retry=0", "--worker.timeout=1s")

	id := queueDemo(t, base, `{"id":"slow","sleep":"10s"}`)

	assert.Equal(t, "context deadline exceeded", waitForTask(t, w, "task failed", id).Error)
}

// Runs alone: the 400ms runs must overlap, a time bound load could break.
func TestAWorkerRunsUpToItsConcurrencyAtATime(t *testing.T) {
	base, w := startQueue(t, "--worker.concurrency=2")

	ids := map[string]bool{}
	for i := range 5 {
		ids[queueDemo(t, base, `{"id":"d`+strconv.Itoa(i)+`","sleep":"400ms"}`)] = true
	}
	for id := range ids {
		waitForTask(t, w, "task done", id)
	}

	running, most := 0, 0
	for _, l := range w.seen() {
		switch l.Msg {
		case "demo task started":
			running++
			most = max(most, running)
		case "demo task finished":
			running--
		}
	}
	assert.Equal(t, 2, most)
}

func TestAPanickingTaskFailsWithoutStoppingTheWorker(t *testing.T) {
	t.Parallel()
	base, w := startQueue(t, "--worker.max_retry=0")

	bad := queueDemo(t, base, `{"id":"bad","panic":true}`)
	panicked := waitForTask(t, w, "task panicked", bad)
	good := queueDemo(t, base, `{"id":"good"}`)

	assert.Contains(t, panicked.raw, "demo task panic")
	assert.Equal(t, "task panicked: demo task panic", waitForTask(t, w, "task failed", bad).Error)
	waitForTask(t, w, "task done", good)
	assert.Len(t, deadTasks(t, base), 1)
}

func TestTaskMetricsAppearOnTheManagementPort(t *testing.T) {
	t.Parallel()
	base, w := startQueue(t, "--worker.max_retry=0")
	admin := w.listening(t, "admin server listening")

	ok := queueDemo(t, base, `{"id":"ok"}`)
	waitForTask(t, w, "task done", ok)
	bad := queueDemo(t, base, `{"id":"bad","fail":1}`)
	waitForTask(t, w, "task failed", bad)
	panics := queueDemo(t, base, `{"id":"panics","panic":true}`)
	waitForTask(t, w, "task failed", panics)

	m := scrape(t, admin)
	assert.Equal(t, 1.0, m[`worker_tasks_total{result="success",type="demo"}`])
	assert.Equal(t, 2.0, m[`worker_tasks_total{result="failure",type="demo"}`])
	assert.Equal(t, 1.0, m[`worker_task_duration_seconds_count{result="success",type="demo"}`])
	assert.Equal(t, 2.0, m[`worker_task_duration_seconds_count{result="failure",type="demo"}`])
	assert.Positive(t, m[`worker_task_duration_seconds_sum{result="success",type="demo"}`])
}

func TestServeCanRunTheWorkerInTheSameProcess(t *testing.T) {
	t.Parallel()
	srv := testkit.StartRedis(t.Context(), t)
	s, base := startHTTP(t, nil, "--redis.addr="+srv.Addr(), "--with_worker")
	ada := createUser(t, base, "ada")

	testkit.AssertOK(t, request(t, http.MethodPost, base+"/users/"+ada.ID+"/welcome", ""), nil)

	assert.Equal(t, ada.ID, taskLog(t, s.waitFor(t, "welcome message sent", "")).User)
	require.NoError(t, s.Signal(t.Context(), syscall.SIGTERM))
	code, events := s.exit(t)
	require.Equal(t, 0, code, s.Stderr())
	assert.Equal(t, []string{
		"component starting tracing",
		"component starting admin",
		"component starting worker",
		"component starting http",
		"component starting second",
		"component starting drain",
		"component stopping drain",
		"component stopped drain",
		"component stopping second",
		"component stopped second",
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

func TestStoppingTheWorkerFinishesTheTasksInFlight(t *testing.T) {
	t.Parallel()
	base, w := startQueue(t)
	id := queueDemo(t, base, `{"id":"long","sleep":"1s"}`)
	waitForDemo(t, w, "demo task started", "long")

	require.NoError(t, w.Signal(t.Context(), syscall.SIGTERM))

	waitForTask(t, w, "task done", id)
	code, events := w.exit(t)
	assert.Equal(t, 0, code, w.Stderr())
	assert.Equal(t, []string{
		"component starting tracing",
		"component starting admin",
		"component starting worker",
		"component stopping worker",
		"component stopped worker",
		"component stopping admin",
		"component stopped admin",
		"component stopping tracing",
		"component stopped tracing",
	}, events)
}

func TestAWorkerStillRunningATaskAtTheShutdownTimeoutExitsUncleanlyInTime(t *testing.T) {
	// Repeated: the stop races the process exit, which must neither panic
	// nor lose the task. The run is given up at the timeout itself; its task
	// is put back in the queue, or taken back once its lease expires, and
	// another worker runs it.
	srv := testkit.StartRedis(t.Context(), t)
	rdb := redisClient(t, srv)
	_, base := startHTTP(t, demoRoutes, "--redis.addr="+srv.Addr())
	var ids []string
	for i := range 5 {
		w := startWorker(t, srv, demoRoutes, "--shutdown.timeout=2s")
		demo := "too-long" + strconv.Itoa(i)
		ids = append(ids, queueDemo(t, base, `{"id":"`+demo+`","sleep":"3s"}`))
		waitForDemo(t, w, "demo task started", demo)

		began := time.Now()
		require.NoError(t, w.Signal(t.Context(), syscall.SIGTERM))
		code, _ := w.exit(t)

		assert.Equal(t, 1, code, w.Stderr())
		assert.Contains(t, w.Stderr(), "stop timed out after 2s")
		assert.NotContains(t, w.Stderr(), "panic")
		assert.GreaterOrEqual(t, time.Since(began), 2*time.Second, "the run had the whole timeout")
		assert.Less(t, time.Since(began), 5*time.Second)
	}

	// Another worker runs every task to the end: the queue then forgets it.
	startWorker(t, srv, demoRoutes)
	require.Eventually(t, func() bool {
		for _, id := range ids {
			if n, err := rdb.Exists(t.Context(), "asynq:{default}:t:"+id).Result(); err != nil || n != 0 {
				return false
			}
		}
		return true
	}, 2*time.Minute, time.Second, "every task ran to the end")
	assert.Empty(t, deadTasks(t, base), "none failed for good")
}

func TestTheWorkerNeedsRedis(t *testing.T) {
	t.Parallel()
	for _, args := range [][]string{{"worker"}, {"serve", "--with_worker", "--db.dsn=root@tcp(127.0.0.1:1)/x"}} {
		r := run(t, nil, args...)

		assert.NotEqual(t, 0, r.code, args)
		assert.Contains(t, r.stderr, "redis.addr: the task queue needs a Redis server", args)
	}
}

func TestInvalidWorkerOptionsAreRejected(t *testing.T) {
	t.Parallel()
	for _, arg := range []string{"--worker.concurrency=0", "--worker.max_retry=-1", "--worker.retry_delay=0s", "--worker.timeout=-1s"} {
		r := run(t, nil, "worker", arg)

		assert.NotEqual(t, 0, r.code, arg)
		key, _, _ := strings.Cut(strings.TrimPrefix(arg, "--"), "=")
		assert.Contains(t, r.stderr, key+": invalid value", arg)
	}
}

// logTime returns the time a log line was written.
func logTime(t *testing.T, l logLine) time.Time {
	t.Helper()
	var f struct {
		Time time.Time `json:"time"`
	}
	require.NoError(t, json.Unmarshal([]byte(l.raw), &f), l.raw)
	return f.Time
}

func TestADelayedTaskNeverStartsEarlyWhateverTheSubsecondItIsQueuedAt(t *testing.T) {
	t.Parallel()
	base, w := startQueue(t)
	const n = 8
	queued := map[string]time.Time{}
	for i := range n {
		id := "phase" + strconv.Itoa(i)
		queued[id] = time.Now()
		queueDemo(t, base, `{"id":"`+id+`","delay":"1s"}`)
		time.Sleep(time.Second / n) // spread over the phases of a second
	}

	for id, at := range queued {
		started := logTime(t, waitForDemo(t, w, "demo task started", id))
		assert.GreaterOrEqual(t, started.Sub(at), time.Second, "%s started %s after it was queued", id, started.Sub(at))
	}
}

func TestARetryNeverStartsBeforeItsDelayWhateverTheSubsecondItFailsAt(t *testing.T) {
	t.Parallel()
	base, w := startQueue(t, "--worker.retry_delay=1s")
	const n = 8
	ids := map[string]string{}
	for i := range n {
		demo := "retry" + strconv.Itoa(i)
		ids[queueDemo(t, base, `{"id":"`+demo+`","fail":1}`)] = demo
		time.Sleep(time.Second / n)
	}

	for id, demo := range ids {
		failed := logTime(t, waitForTask(t, w, "task failed", id).logLine)
		waitForDemo(t, w, "demo task started", demo) // the first run
		retried := logTime(t, waitForDemo(t, w, "demo task started", demo))
		assert.GreaterOrEqual(t, retried.Sub(failed), time.Second, "%s retried %s after it failed", demo, retried.Sub(failed))
	}
}

func TestATaskThatFinishesWithinTheShutdownTimeoutIsNotCutShort(t *testing.T) {
	base, w := startQueue(t, "--shutdown.timeout=2s")
	id := queueDemo(t, base, `{"id":"just-in-time","sleep":"1800ms"}`)
	waitForDemo(t, w, "demo task started", "just-in-time")

	require.NoError(t, w.Signal(t.Context(), syscall.SIGTERM))

	waitForTask(t, w, "task done", id)
	code, _ := w.exit(t)
	assert.Equal(t, 0, code, w.Stderr())
}

func TestTheWorkerPollingTheQueueStartsNoTrace(t *testing.T) {
	t.Parallel()
	srv := testkit.StartRedis(t.Context(), t)
	recv := startOTLPReceiver(t, 0)
	s, base := startHTTP(t, nil, "--redis.addr="+srv.Addr(), "--with_worker", "--tracing.endpoint="+recv.root+"/v1/traces")
	ada := createUser(t, base, "ada")
	r := request(t, http.MethodPost, base+"/users/"+ada.ID+"/welcome", "")
	s.waitFor(t, "task done", "")
	time.Sleep(time.Second) // the worker polls the queue meanwhile
	stop(t, s)

	var roots []string
	var task span
	for _, e := range recv.got() {
		for _, sp := range decodeSpans(t, e.body) {
			if sp.parentID == "" {
				roots = append(roots, sp.name)
			}
			if sp.name == "task user:welcome" {
				task = sp
			}
		}
	}
	assert.ElementsMatch(t, []string{"POST /users", "POST /users/:id/welcome"}, roots, "only the requests start traces")
	assert.Equal(t, r.Body.TraceID, task.traceID, "the task's span is in the trace of the request that queued it")
}
