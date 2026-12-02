package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/hongling2511/corekit/app"
	"github.com/hongling2511/corekit/obs"
	"github.com/hongling2511/corekit/redisx"
	"github.com/hongling2511/corekit/worker"
)

// The sample's tasks. A request handler queues one with worker.Client and
// answers at once; a worker, `sample worker` or `sample serve
// --with_worker`, runs it with the handler registered for its type.
const (
	// welcomeTask sends a user a welcome message (here: logs it).
	welcomeTask = "user:welcome"
	// demoTask, registered with the demo routes, runs as its payload says:
	// it sleeps, panics or fails, to demonstrate the worker's behaviour.
	demoTask = "demo"
)

type welcomePayload struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

func sendWelcome(ctx context.Context, payload []byte) error {
	var p welcomePayload
	if err := json.Unmarshal(payload, &p); err != nil {
		return fmt.Errorf("welcome payload: %w", err)
	}
	slog.InfoContext(ctx, "welcome message sent", "user", p.ID, "name", p.Name)
	return nil
}

// demoPayload says how a demo task runs: it sleeps for Sleep, then panics
// when Panic is set, then fails while it has been retried fewer than Fail
// times.
type demoPayload struct {
	ID    string `json:"id"`
	Sleep string `json:"sleep,omitempty"`
	Panic bool   `json:"panic,omitempty"`
	Fail  int    `json:"fail,omitempty"`
}

func runDemo(ctx context.Context, payload []byte) error {
	var p demoPayload
	if err := json.Unmarshal(payload, &p); err != nil {
		return fmt.Errorf("demo payload: %w", err)
	}
	slog.InfoContext(ctx, "demo task started", "demo", p.ID)
	if p.Sleep != "" {
		d, err := time.ParseDuration(p.Sleep)
		if err != nil {
			return fmt.Errorf("demo payload: %w", err)
		}
		select {
		case <-time.After(d):
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	if p.Panic {
		panic("demo task panic")
	}
	if worker.Retried(ctx) < p.Fail {
		return errors.New("demo task failure")
	}
	slog.InfoContext(ctx, "demo task finished", "demo", p.ID)
	return nil
}

// newWorker returns the task worker, borrowing rdb, with the sample's
// handlers registered, and the demo one when demo is set.
func newWorker(opts *Options, rdb *redisx.Client, tracer *obs.Tracer, metrics *obs.Metrics, demo bool) *worker.Server {
	w := worker.NewServer(&opts.Worker, rdb, tracer, metrics)
	w.Handle(welcomeTask, sendWelcome)
	if demo {
		w.Handle(demoTask, runDemo)
	}
	return w
}

// errNoRedis is the error of a subcommand or option that needs a task queue
// without redis.addr.
var errNoRedis = errors.New("redis.addr: the task queue needs a Redis server")

// `worker` runs the management server and the task worker: the tasks queued
// by `serve` in the Redis redis.addr names. The demo variable
// SAMPLE_DEMO_ROUTES also registers the demo task.
func workerCommand(opts *Options) app.Command {
	return app.Command{
		Name:  "worker",
		Short: "Run the task worker until SIGINT or SIGTERM",
		Run: func(ctx context.Context) error {
			if opts.Redis.Addr == "" {
				return errNoRedis
			}
			demo, err := demoRoutes()
			if err != nil {
				return err
			}
			tracer, err := obs.NewTracer(ctx, &opts.Tracing, "sample")
			if err != nil {
				return err
			}
			// The worker and the readiness check share the process's one client.
			rdb := redisx.New(&opts.Redis, tracer)
			metrics := obs.NewMetrics()
			admin := obs.NewAdmin(&opts.Admin, metrics)
			admin.AddReadinessCheck("redis", func(ctx context.Context) error { return redisx.Ping(ctx, rdb) })
			if err := app.RunComponents(ctx, opts.Shutdown.Timeout, tracer, admin, newWorker(opts, rdb, tracer, metrics, demo)); err != nil {
				// The connections go with the process: a worker given up at
				// the timeout may still be using the client.
				return err
			}
			return rdb.Close()
		},
	}
}
