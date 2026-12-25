package worker

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/hibiken/asynq"

	"github.com/hongling2511/corekit/obs"
	"github.com/hongling2511/corekit/redisx"
)

// Client queues tasks for the workers sharing its Redis, and lists the dead
// ones. It is safe for concurrent use.
type Client struct {
	opts      Options
	tracer    *obs.Tracer
	client    *asynq.Client
	inspector *asynq.Inspector
}

// NewClient returns a client that queues tasks, with the max_retry and
// timeout of opts, through rdb: the program's Redis client, from
// redisx.New, which it borrows and does not close. Its calls are client
// spans in the trace of the context they are made with.
func NewClient(opts *Options, rdb *redisx.Client, tracer *obs.Tracer) *Client {
	return &Client{
		opts:      *opts,
		tracer:    tracer,
		client:    asynq.NewClientFromRedisClient(rdb),
		inspector: asynq.NewInspectorFromRedisClient(rdb),
	}
}

// EnqueueOption changes how one task is queued.
type EnqueueOption func(*enqueueOptions)

type enqueueOptions struct {
	delay   time.Duration
	timeout time.Duration
}

// Delay makes the task wait d before a worker runs it.
func Delay(d time.Duration) EnqueueOption {
	return func(o *enqueueOptions) { o.delay = d }
}

// Timeout bounds each run of the task by d instead of worker.timeout. Like
// worker.timeout, it is rounded up to whole seconds; a d that is not
// positive leaves worker.timeout.
func Timeout(d time.Duration) EnqueueOption {
	return func(o *enqueueOptions) {
		if d > 0 {
			o.timeout = d
		}
	}
}

// Enqueue queues a task of type taskType with payload and returns its ID.
// The trace of ctx goes with the task: its run continues that trace, and
// every record its handler logs with its context carries the same
// trace_id.
func (c *Client) Enqueue(ctx context.Context, taskType string, payload []byte, opts ...EnqueueOption) (string, error) {
	o := enqueueOptions{timeout: c.opts.Timeout}
	for _, opt := range opts {
		opt(&o)
	}
	header := http.Header{}
	c.tracer.Inject(ctx, header)
	headers := map[string]string{}
	for k := range header {
		headers[k] = header.Get(k)
	}
	// The queue keeps timeouts in whole seconds: round up, never to none.
	timeout := (o.timeout + time.Second - 1).Truncate(time.Second)
	task := asynq.NewTaskWithHeaders(taskType, payload, headers, asynq.MaxRetry(c.opts.MaxRetry), asynq.Timeout(timeout))
	var taskOpts []asynq.Option
	if o.delay > 0 {
		taskOpts = append(taskOpts, asynq.ProcessAt(notBefore(time.Now().Add(o.delay))))
	}
	info, err := c.client.EnqueueContext(ctx, task, taskOpts...)
	if err != nil {
		return "", fmt.Errorf("enqueue %s: %w", taskType, err)
	}
	return info.ID, nil
}

// DeadTask is a task whose retries ran out: it stays in the dead letter
// queue, not run again.
type DeadTask struct {
	ID       string
	Type     string
	Payload  []byte
	Retried  int       // retries run before it was given up
	Error    string    // the error of its last run
	FailedAt time.Time // when its last run failed
}

// DeadTasks returns up to limit (at least 1) dead tasks, the most recent
// failure first. DeadTaskPage reads them page by page, with their number.
func (c *Client) DeadTasks(ctx context.Context, limit int) ([]DeadTask, error) {
	type result struct {
		infos []*asynq.TaskInfo
		err   error
	}
	// The inspector takes no context: the call is left to finish on its own
	// when ctx ends first.
	done := make(chan result, 1)
	go func() {
		infos, err := c.inspector.ListArchivedTasks(queue, asynq.PageSize(max(limit, 1)))
		done <- result{infos, err}
	}()
	var r result
	select {
	case r = <-done:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	if errors.Is(r.err, asynq.ErrQueueNotFound) {
		return []DeadTask{}, nil // no task was ever queued
	}
	if r.err != nil {
		return nil, fmt.Errorf("list dead tasks: %w", r.err)
	}
	return deadTasks(r.infos), nil
}

// DeadTaskPage returns one page of the dead tasks, the most recent failure
// first, and how many there are in all. Pages count from 1 and hold up to
// size (at least 1) tasks; one past the end is empty. The queue keeps the
// latest 10000 dead tasks, each for 90 days.
func (c *Client) DeadTaskPage(ctx context.Context, page, size int) ([]DeadTask, int, error) {
	type result struct {
		infos []*asynq.TaskInfo
		total int
		err   error
	}
	page = min(max(page, 1), maxDeadTaskPage) // no overflow in the inspector
	// The inspector takes no context: the calls are left to finish on their
	// own when ctx ends first.
	done := make(chan result, 1)
	go func() {
		var r result
		if r.infos, r.err = c.inspector.ListArchivedTasks(queue, asynq.Page(page), asynq.PageSize(max(size, 1))); r.err == nil {
			var info *asynq.QueueInfo
			if info, r.err = c.inspector.GetQueueInfo(queue); r.err == nil {
				r.total = info.Archived
			}
		}
		done <- r
	}()
	var r result
	select {
	case r = <-done:
	case <-ctx.Done():
		return nil, 0, ctx.Err()
	}
	if errors.Is(r.err, asynq.ErrQueueNotFound) {
		return []DeadTask{}, 0, nil // no task was ever queued
	}
	if r.err != nil {
		return nil, 0, fmt.Errorf("list dead tasks: %w", r.err)
	}
	return deadTasks(r.infos), r.total, nil
}

// maxDeadTaskPage is past the last page of any size.
const maxDeadTaskPage = 1 << 20

func deadTasks(infos []*asynq.TaskInfo) []DeadTask {
	tasks := make([]DeadTask, 0, len(infos))
	for _, i := range infos {
		tasks = append(tasks, DeadTask{ID: i.ID, Type: i.Type, Payload: i.Payload, Retried: i.Retried, Error: i.LastErr, FailedAt: i.LastFailedAt})
	}
	return tasks
}

// notBefore returns t rounded up to a whole second. The queue keeps the
// time a task becomes ready in whole seconds, truncated: rounded up, the
// task never runs before t.
func notBefore(t time.Time) time.Time {
	if r := t.Truncate(time.Second); r.Before(t) {
		return r.Add(time.Second)
	}
	return t
}
