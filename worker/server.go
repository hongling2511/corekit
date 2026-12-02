// Package worker is corekit's task worker role: handlers registered by task
// type name, a Client that queues tasks from anywhere, such as a request
// handler, and a Server, the lifecycle component that runs them.
//
// A handler returning an error, or panicking, fails the run: the task is
// retried after a growing delay until worker.max_retry retries have failed,
// then it goes to the dead letter queue, where Client.DeadTasks lists it.
// Tasks can wait before their first run (Delay), each run has a deadline
// (worker.timeout, or Timeout for one task), and a worker runs up to
// worker.concurrency tasks at a time.
//
// A run whose worker dies (killed, or exiting before Stop put its task back)
// keeps its task leased until the lease expires; the queue then counts it as
// a failed attempt: retried when retries are left, dead otherwise. Handlers
// should be idempotent: a task runs at least once while retries are left.
//
// The queue lives in Redis, reached through the program's redisx client,
// and is run by asynq; its types do not appear in this package's API, so
// the business code does not depend on it.
package worker

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"os"
	"runtime/debug"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/hibiken/asynq"

	"github.com/hongling2511/corekit/log"
	"github.com/hongling2511/corekit/obs"
	"github.com/hongling2511/corekit/redisx"
)

// queue is the one queue the clients and servers use.
const queue = "default"

// Handler runs one task with its payload. ctx carries the run's deadline
// and the trace of the context the task was queued with. Returning an
// error fails the run.
type Handler func(ctx context.Context, payload []byte) error

// Server is the task worker component: it runs the tasks queued in Redis
// with the handler registered for their type.
type Server struct {
	opts     Options
	tracer   *obs.Tracer
	metrics  *obs.Metrics
	srv      *asynq.Server
	handlers map[string]Handler

	mu      sync.Mutex
	running int           // handlers running
	idle    chan struct{} // closed when running drops to 0, while Stop waits for that
	closing atomic.Bool   // Stop is putting the tasks still running back in the queue
}

// NewServer returns a worker configured by opts that takes tasks through
// rdb, the program's Redis client from redisx.New, which it borrows and does
// not close; it traces each run with tracer and records it into metrics.
// Polling the queue carries no span, so redisx does not trace it.
//
// Close rdb only once Stop has returned: a Stop given up at its deadline
// may still be using it, and closing it under the worker crashes the
// process. A program that exits on a failed stop can leave it to the exit.
func NewServer(opts *Options, rdb *redisx.Client, tracer *obs.Tracer, metrics *obs.Metrics) *Server {
	s := &Server{opts: *opts, tracer: tracer, metrics: metrics, handlers: map[string]Handler{}}
	s.srv = asynq.NewServerFromRedisClient(rdb, asynq.Config{
		Concurrency:    opts.Concurrency,
		Queues:         map[string]int{queue: 1},
		RetryDelayFunc: s.retryDelay,
		Logger:         asynqLogger{},
		LogLevel:       asynq.WarnLevel,
		// Delayed tasks and retries become ready within this interval.
		DelayedTaskCheckInterval: time.Second,
		// An idle worker polls the queue every 100ms to 300ms; Stop waits for
		// the poll in progress.
		TaskCheckInterval: 200 * time.Millisecond,
		// Stop waits for the runs in flight itself; Shutdown then pushes
		// back to the queue only the tasks no handler has started.
		ShutdownTimeout: time.Nanosecond,
	})
	return s
}

// Handle registers h for the tasks of type taskType. Register every
// handler at start-up, before Start; registering a type twice, or an empty
// one, panics. A task with no handler fails and is retried.
func (s *Server) Handle(taskType string, h Handler) {
	if taskType == "" {
		panic("worker: empty task type")
	}
	if _, ok := s.handlers[taskType]; ok {
		panic(fmt.Sprintf("worker: task type %q registered twice", taskType))
	}
	s.handlers[taskType] = h
}

// Name returns "worker".
func (s *Server) Name() string { return "worker" }

// Start takes tasks until Stop, or until ctx is cancelled.
func (s *Server) Start(ctx context.Context) error {
	if err := s.srv.Start(asynq.HandlerFunc(s.run)); err != nil {
		return err
	}
	slog.InfoContext(ctx, "task worker started", "concurrency", s.opts.Concurrency, "types", slices.Sorted(maps.Keys(s.handlers)))
	<-ctx.Done()
	return nil
}

// Stop stops taking tasks and waits for the runs in flight to finish, until
// ctx is done. Then it gives up on them: it cancels their contexts and tries
// to put their tasks back in the queue, to run again from the start; a
// program that exits at once may not let it, and the queue then takes the
// tasks back once their lease expires (see the package documentation).
func (s *Server) Stop(ctx context.Context) error {
	// asynq's Stop returns once its polling loop has taken its last task,
	// within one poll; a run starts only after that task is taken, so wait
	// for it before counting the runs in flight.
	stopped := make(chan struct{})
	go func() {
		s.srv.Stop()
		close(stopped)
	}()
	var err error
	select {
	case <-stopped:
		select {
		case <-s.drained():
		case <-ctx.Done():
			err = fmt.Errorf("tasks still running, putting them back in the queue: %w", ctx.Err())
		}
	case <-ctx.Done():
		err = fmt.Errorf("tasks still running, putting them back in the queue: %w", ctx.Err())
	}
	// Shutdown puts back in the queue the tasks of the runs still going,
	// and of any taken in the last poll whose run had not begun, and
	// cancels their contexts.
	s.closing.Store(true)
	s.srv.Shutdown()
	<-stopped
	return err
}

// drained returns a channel closed once no handler runs.
func (s *Server) drained() <-chan struct{} {
	s.mu.Lock()
	defer s.mu.Unlock()
	ch := make(chan struct{})
	if s.running == 0 {
		close(ch)
		return ch
	}
	s.idle = ch
	return ch
}

func (s *Server) begin() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.running++
}

func (s *Server) end() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.running--
	if s.running == 0 && s.idle != nil {
		close(s.idle)
		s.idle = nil
	}
}

// run runs one task with its handler: in a span continuing the trace it
// was queued with, logged, recorded into the metrics, a panic recovered as
// a failure.
func (s *Server) run(ctx context.Context, task *asynq.Task) (err error) {
	s.begin()
	defer s.end()
	header := http.Header{}
	for k, v := range task.Headers() {
		header.Set(k, v)
	}
	ctx, traceID, endSpan := s.tracer.StartServerSpan(ctx, "task "+task.Type(), header)
	defer endSpan()
	ctx = log.WithTraceID(ctx, traceID)
	id, _ := asynq.GetTaskID(ctx)
	retried, _ := asynq.GetRetryCount(ctx)
	maxRetry, _ := asynq.GetMaxRetry(ctx)
	attrs := []any{"task", task.Type(), "task_id", id, "retried", retried}
	began := time.Now()
	defer func() {
		if v := recover(); v != nil {
			slog.ErrorContext(ctx, "task panicked", append(attrs, "panic", fmt.Sprint(v), "stack", string(debug.Stack()))...)
			err = fmt.Errorf("task panicked: %v", v)
		}
		d := time.Since(began)
		if err != nil && s.closing.Load() && errors.Is(ctx.Err(), context.Canceled) {
			// Stop gave up on the run and cancelled it: not a failure of the
			// task, which goes back to the queue, now or once its lease expires.
			slog.WarnContext(ctx, "task cancelled at shutdown", append(attrs, "duration", d)...)
			return
		}
		s.metrics.RecordTask(ctx, task.Type(), err != nil, d)
		if err != nil {
			slog.ErrorContext(ctx, "task failed", append(attrs, "duration", d, "error", err.Error(), "dead", retried >= maxRetry)...)
			return
		}
		slog.InfoContext(ctx, "task done", append(attrs, "duration", d)...)
	}()
	h, ok := s.handlers[task.Type()]
	if !ok {
		return fmt.Errorf("no handler for task type %q", task.Type())
	}
	return h(ctx, task.Payload())
}

// retryDelay waits worker.retry_delay before the first retry and doubles it
// for each later one, up to an hour (or retry_delay, when that is longer).
// The queue truncates the retry time to a whole second, so the delay runs
// to the whole second after it: the retry never starts early.
func (s *Server) retryDelay(n int, _ error, _ *asynq.Task) time.Duration {
	d := s.opts.RetryDelay
	for range n {
		if d >= time.Hour {
			break
		}
		d *= 2
	}
	d = max(min(d, time.Hour), s.opts.RetryDelay)
	now := time.Now()
	return notBefore(now.Add(d)).Sub(now)
}

// Retried returns how many times the task whose run ctx belongs to has been
// retried before this run: 0 on its first run.
func Retried(ctx context.Context) int {
	n, _ := asynq.GetRetryCount(ctx)
	return n
}

// asynqLogger hands asynq's log lines to the default slog logger as
// "task queue" records.
type asynqLogger struct{}

func (asynqLogger) Debug(args ...any) { slog.Debug("task queue", "detail", fmt.Sprint(args...)) }
func (asynqLogger) Info(args ...any)  { slog.Info("task queue", "detail", fmt.Sprint(args...)) }
func (asynqLogger) Warn(args ...any)  { slog.Warn("task queue", "detail", fmt.Sprint(args...)) }
func (asynqLogger) Error(args ...any) { slog.Error("task queue", "detail", fmt.Sprint(args...)) }

// Fatal logs and ends the process, as asynq expects of it.
func (asynqLogger) Fatal(args ...any) {
	slog.Error("task queue", "detail", fmt.Sprint(args...))
	os.Exit(1)
}
