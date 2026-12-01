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
	rdb       interface{ Close() error }
	client    *asynq.Client
	inspector *asynq.Inspector
}

// NewClient returns a client of the Redis that redis configures, queuing
// tasks with the max_retry and timeout of opts. Its Redis calls are client
// spans started with tracer, in the trace of the context they are made
// with, as redisx.New makes them. It does not connect: connections are
// opened on first use. Close it once the program is done with it.
func NewClient(opts *Options, redis *redisx.Options, tracer *obs.Tracer) *Client {
	rdb := redisx.New(redis, tracer)
	return &Client{
		opts:      *opts,
		tracer:    tracer,
		rdb:       rdb,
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
		taskOpts = append(taskOpts, asynq.ProcessIn(o.delay))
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
// failure first.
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
	tasks := make([]DeadTask, 0, len(r.infos))
	for _, i := range r.infos {
		tasks = append(tasks, DeadTask{ID: i.ID, Type: i.Type, Payload: i.Payload, Retried: i.Retried, Error: i.LastErr, FailedAt: i.LastFailedAt})
	}
	return tasks, nil
}

// Close closes the client's connections, unless ctx is already done.
func (c *Client) Close(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return c.rdb.Close()
}
