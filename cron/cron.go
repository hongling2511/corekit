// Package cron is corekit's scheduler role. A job is a name, a cron
// expression and a function: the name and the expression are registered on
// a Registry before the configuration loads, so start-up validation knows
// the jobs; the functions, which need what the program opens later, are
// given to New. The Scheduler it returns is a lifecycle component.
package cron

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"regexp"
	"runtime/debug"
	"slices"
	"strings"
	"sync"
	"time"

	robfig "github.com/robfig/cron/v3"
	"github.com/spf13/pflag"

	"github.com/hongling2511/corekit/log"
	"github.com/hongling2511/corekit/obs"
	"github.com/hongling2511/corekit/redisx"
)

// Options is the scheduler options block. Embed it in an options object
// under the key "cron"; its flag is --cron.timeout. Jobs, set in the
// configuration file, overrides a job's expression or disables it by name:
//
//	cron:
//	  jobs:
//	    cleanup_expired_secrets:
//	      spec: "*/10 * * * *"
//	    report:
//	      disabled: true
type Options struct {
	Timeout time.Duration         `mapstructure:"timeout"` // upper bound of one run of a job
	Jobs    map[string]JobOptions `mapstructure:"jobs"`    // overrides, by job name

	registry *Registry // the registry made for the block, which knows the job names
}

// JobOptions overrides one job.
type JobOptions struct {
	Spec     string `mapstructure:"spec"`     // replaces the job's cron expression; empty keeps it
	Disabled bool   `mapstructure:"disabled"` // the job is not scheduled
}

// NewOptions returns the default scheduler options: a 1m timeout, no
// override.
func NewOptions() *Options {
	return &Options{Timeout: time.Minute, Jobs: map[string]JobOptions{}}
}

// AddFlags declares the block's flags on fs.
func (o *Options) AddFlags(fs *pflag.FlagSet) {
	fs.DurationVar(&o.Timeout, "cron.timeout", o.Timeout, "upper bound of one run of a cron job, such as 1m")
}

// Complete does nothing; the block has no derived fields.
func (o *Options) Complete() error { return nil }

// Validate reports a timeout that is not positive, an override whose
// expression is invalid (see Registry.Register) and an override that names
// no job of the block's registry. Overrides are an error when no registry
// was made for this block, or when the block is a copy of the one the
// registry was made for.
func (o *Options) Validate() error {
	var errs []error
	if o.Timeout <= 0 {
		errs = append(errs, fmt.Errorf("cron.timeout: invalid value %s, want a positive duration", o.Timeout))
	}
	for _, name := range slices.Sorted(maps.Keys(o.Jobs)) {
		spec := o.Jobs[name].Spec
		if spec == "" {
			continue
		}
		if _, err := parse(spec); err != nil {
			errs = append(errs, fmt.Errorf("cron.jobs.%s.spec: invalid value %q, want a cron expression with a run time (%v)", name, spec, err))
		}
	}
	switch {
	case len(o.Jobs) == 0:
	case o.registry == nil:
		errs = append(errs, errors.New("cron.jobs: no job registry checks the names; make one with cron.NewRegistry on this block before the configuration loads"))
	case o.registry.opts != o:
		errs = append(errs, errors.New("cron.jobs: the job registry was made for another copy of this block; make it with cron.NewRegistry on the block the options object holds"))
	default:
		errs = append(errs, o.registry.Validate())
	}
	return errors.Join(errs...)
}

// Func does one run of a job. Its context carries the run's trace ID and
// is cancelled when the run times out or the scheduler is stopped for good.
type Func func(ctx context.Context) error

// Registry holds a program's jobs by name, each with its cron expression.
// It belongs to whoever assembles the program: there is no package-level
// registry.
type Registry struct {
	opts  *Options
	specs map[string]string
	names []string // in registration order
}

// NewRegistry returns an empty registry for opts and makes opts.Validate
// check the overridden names against it. Make it on the block the options
// object holds and register every job on it before the configuration
// loads; only the latest registry made for a block is checked.
func NewRegistry(opts *Options) *Registry {
	r := &Registry{opts: opts, specs: map[string]string{}}
	opts.registry = r
	return r
}

var jobName = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)

// Register adds the job name, run at the times of the cron expression spec:
// five fields (minute hour day-of-month month day-of-week), or six with
// seconds first, or a descriptor such as @hourly or @every 10m (a whole
// number of seconds, at least 1s, run at its multiples since the Unix
// epoch). Times are in UTC, unless the expression starts with CRON_TZ= or
// TZ=, so replicas agree on the run times whatever their time zone. The
// name, used in the configuration, logs, metrics and claim keys, is
// lower-case letters, digits and underscores, starting with a letter. Register at start-up: an
// invalid name or expression, or a name registered twice, is a programming
// error and panics.
func (r *Registry) Register(name, spec string) {
	switch {
	case !jobName.MatchString(name):
		panic(fmt.Sprintf("cron: Register %q: invalid name, want lower-case letters, digits and underscores, starting with a letter", name))
	case r.has(name):
		panic(fmt.Sprintf("cron: %q is already registered", name))
	}
	if _, err := parse(spec); err != nil {
		panic(fmt.Sprintf("cron: Register %q: invalid expression %q: %v", name, spec, err))
	}
	r.specs[name] = spec
	r.names = append(r.names, name)
}

func (r *Registry) has(name string) bool {
	_, ok := r.specs[name]
	return ok
}

// Validate reports every override of the options that names no registered
// job. The options block's Validate calls it.
func (r *Registry) Validate() error {
	var errs []error
	for _, name := range slices.Sorted(maps.Keys(r.opts.Jobs)) {
		if !r.has(name) {
			errs = append(errs, fmt.Errorf("cron.jobs.%s: no such job", name))
		}
	}
	return errors.Join(errs...)
}

// parser accepts five fields, or six with seconds first, and descriptors.
var parser = robfig.NewParser(robfig.SecondOptional | robfig.Minute | robfig.Hour | robfig.Dom | robfig.Month | robfig.Dow | robfig.Descriptor)

// parse parses a job's expression.
func parse(spec string) (sched robfig.Schedule, err error) {
	body := spec
	if strings.HasPrefix(spec, "CRON_TZ=") || strings.HasPrefix(spec, "TZ=") {
		_, body, _ = strings.Cut(spec, " ")
		body = strings.TrimSpace(body)
		if body == "" {
			return nil, errors.New("no expression after the time zone")
		}
	}
	if rest, ok := strings.CutPrefix(body, "@every "); ok {
		// robfig would turn an interval under 1s, a negative one included,
		// into 1s, and drop a fraction of a second.
		d, err := time.ParseDuration(rest)
		if err != nil || d < time.Second || d%time.Second != 0 {
			return nil, errors.New("@every takes a whole number of seconds, at least 1s")
		}
		if body == spec {
			return alignedEvery(d), nil
		}
	}
	defer func() {
		if p := recover(); p != nil { // robfig panics on a CRON_TZ= prefix with nothing after it
			sched, err = nil, fmt.Errorf("unparsable expression: %v", p)
		}
	}()
	s, err := parser.Parse(spec)
	if err != nil {
		return nil, err
	}
	if every, ok := s.(robfig.ConstantDelaySchedule); ok { // behind a time zone prefix, checked above
		return alignedEvery(every.Delay), nil
	}
	// robfig gives the zero time when no run time comes within five years.
	if s.Next(time.Now().UTC()).IsZero() {
		return nil, errors.New("the expression has no run time")
	}
	return s, nil
}

// alignedEvery runs at the multiples of an interval, a whole number of
// seconds, since the Unix epoch, so every replica computes the same run
// times.
type alignedEvery time.Duration

func (d alignedEvery) Next(t time.Time) time.Time {
	secs := int64(time.Duration(d) / time.Second)
	return time.Unix((t.Unix()/secs+1)*secs, 0).UTC()
}

// scheduled is a job as the configuration leaves it.
type scheduled struct {
	name     string
	spec     string
	run      Func
	schedule robfig.Schedule
}

// Scheduler runs jobs on their schedules. It is a lifecycle component.
type Scheduler struct {
	timeout  time.Duration
	jobs     []scheduled
	disabled []string // names of the jobs the configuration disables
	client   *redisx.Client
	tracer   *obs.Tracer
	metrics  *obs.Metrics

	mu      sync.Mutex
	quit    chan struct{} // closed by Stop: no further run starts
	stopped bool
	loops   sync.WaitGroup
}

// New returns a scheduler of the jobs of r, as r's options override them,
// each run by its function in funcs. Each run is traced with tracer and
// recorded into metrics; the replicas sharing the Redis of client run each
// run time of a job at most once, with no retry, while its claim key is
// neither lost nor moved back. It reports what r.Validate reports, a
// registered job without a function, a function for no registered job and
// a nil client.
func New(r *Registry, client *redisx.Client, tracer *obs.Tracer, metrics *obs.Metrics, funcs map[string]Func) (*Scheduler, error) {
	opts := r.opts
	s := &Scheduler{timeout: opts.Timeout, client: client, tracer: tracer, metrics: metrics, quit: make(chan struct{})}
	errs := []error{r.Validate()}
	if client == nil {
		errs = append(errs, errors.New("cron: no Redis client for the job claims"))
	}
	for _, name := range slices.Sorted(maps.Keys(funcs)) {
		if !r.has(name) {
			errs = append(errs, fmt.Errorf("cron job %q: a function for a job not registered", name))
		}
	}
	for _, name := range r.names {
		run := funcs[name]
		if run == nil {
			errs = append(errs, fmt.Errorf("cron job %q: no function", name))
			continue
		}
		o := opts.Jobs[name]
		if o.Disabled {
			s.disabled = append(s.disabled, name)
			continue
		}
		spec := r.specs[name]
		if o.Spec != "" {
			spec = o.Spec
		}
		sched, err := parse(spec)
		if err != nil {
			errs = append(errs, fmt.Errorf("cron.jobs.%s.spec: invalid value %q: %w", name, spec, err))
			continue
		}
		s.jobs = append(s.jobs, scheduled{name: name, spec: spec, run: run, schedule: sched})
	}
	if err := errors.Join(errs...); err != nil {
		return nil, err
	}
	return s, nil
}

// Name returns "cron".
func (s *Scheduler) Name() string { return "cron" }

// Start runs every job on its schedule until Stop, or until ctx is
// cancelled, which also cancels the runs in progress.
func (s *Scheduler) Start(ctx context.Context) error {
	s.mu.Lock()
	if s.stopped {
		s.mu.Unlock()
		return nil
	}
	for _, name := range s.disabled {
		slog.InfoContext(ctx, "cron job disabled", "job", name)
	}
	for _, j := range s.jobs {
		slog.InfoContext(ctx, "cron job scheduled", "job", j.name, "spec", j.spec)
		s.loops.Go(func() { s.loop(ctx, j) })
	}
	s.mu.Unlock()
	select {
	case <-ctx.Done():
	case <-s.quit:
	}
	s.loops.Wait()
	return nil
}

// Stop starts no further run and waits for the runs in progress to end,
// also those abandoned at their timeout, giving up when ctx is done.
func (s *Scheduler) Stop(ctx context.Context) error {
	s.mu.Lock()
	if !s.stopped {
		s.stopped = true
		close(s.quit)
	}
	s.mu.Unlock()
	done := make(chan struct{})
	go func() {
		s.loops.Wait()
		close(done)
	}()
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// loop runs j at each of its run times, one run at a time: a run time
// reached while the previous run is still going, also one abandoned at its
// timeout, is skipped. Once stopped it waits for that run, until ctx is
// cancelled.
func (s *Scheduler) loop(ctx context.Context, j scheduled) {
	var running <-chan struct{} // closed when the latest run's function returns
	for {
		next := j.schedule.Next(time.Now().UTC())
		timer := time.NewTimer(time.Until(next))
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-s.quit:
			timer.Stop()
			if running != nil {
				select {
				case <-running:
				case <-ctx.Done():
				}
			}
			return
		case <-timer.C:
		}
		if running != nil {
			select {
			case <-running:
			default:
				slog.WarnContext(ctx, "cron job skipped", "job", j.name, "tick", next, "reason", "the previous run is still going")
				continue
			}
		}
		running = s.run(ctx, j, next)
	}
}

// run does one run of j for the run time tick, in a trace of its own,
// unless a replica has claimed that run time or a later one.
// It returns a channel closed when the job's function returns, nil when it
// did not run.
func (s *Scheduler) run(ctx context.Context, j scheduled, tick time.Time) <-chan struct{} {
	ctx, traceID, end := s.tracer.StartServerSpan(ctx, "cron "+j.name, nil)
	defer end()
	ctx = log.WithTraceID(ctx, traceID)
	if !s.claim(ctx, j, tick) {
		return nil
	}
	began := time.Now()
	slog.InfoContext(ctx, "cron job started", "job", j.name, "tick", tick)
	o, returned := s.call(ctx, j)
	took := time.Since(began)
	// Recorded before the log line, so a run logged as finished is measured.
	s.metrics.RecordCronRun(ctx, j.name, o.result, took)
	attrs := []any{"job", j.name, "tick", tick, "duration", took, "result", o.result}
	switch {
	case o.result == "panic":
		slog.ErrorContext(ctx, "cron job finished", append(attrs, "panic", fmt.Sprint(o.recovered), "stack", o.stack)...)
	case o.err != nil:
		slog.ErrorContext(ctx, "cron job finished", append(attrs, "error", o.err)...)
	default:
		slog.InfoContext(ctx, "cron job finished", attrs...)
	}
	return returned
}

// outcome is how a run ended.
type outcome struct {
	result    string // ok, error, panic, timeout or canceled
	err       error
	at        time.Time // when the function returned
	recovered any       // the panic's value
	stack     string
}

// call calls j.Run with a context that times out after the timeout and
// returns how it ended, and a channel closed when j.Run returns. A panic is
// recovered. A run still going at the timeout, or when ctx is cancelled, is
// abandoned: its context is cancelled, but it is not waited for here.
func (s *Scheduler) call(ctx context.Context, j scheduled) (outcome, <-chan struct{}) {
	runCtx, cancel := context.WithTimeout(ctx, s.timeout)
	defer cancel()
	done := make(chan outcome, 1)
	returned := make(chan struct{})
	go func() {
		defer close(returned)
		defer func() {
			if p := recover(); p != nil {
				done <- outcome{result: "panic", recovered: p, stack: string(debug.Stack())}
			}
		}()
		err := j.run(runCtx)
		done <- outcome{result: "ok", err: err, at: time.Now()}
	}()
	deadline, _ := runCtx.Deadline()
	var o outcome
	select {
	case o = <-done:
		// A run that returns at or past its deadline, even with nil, did not
		// finish within the timeout: judged by when it returned, not by which
		// of the two was seen first (both are ready at once in a process
		// resumed after a suspension). A run cut by the cancellation of ctx
		// returns with its context done before the deadline.
		late := !o.at.Before(deadline) || (o.err != nil && runCtx.Err() != nil)
		if o.result == "panic" || !late {
			if o.err != nil {
				o.result = "error"
			}
			return o, returned
		}
		if o.err == nil {
			o.err = runCtx.Err()
		}
	case <-runCtx.Done():
		o.err = runCtx.Err()
	}
	if ctx.Err() != nil {
		o.result = "canceled"
	} else {
		o.result = "timeout"
	}
	return o, returned
}

// claim claims j's run time tick for this replica and reports whether it
// got it. The replicas sharing the Redis keep, per job, the latest run time
// one of them claimed (redisx.Advance on the key cron:last:<job>, which never
// expires): a run time is claimed only if it is later, so each one runs at
// most once, also when a replica resumes late, after a pause or with a
// lagging clock, holding a run time another one ran. That holds only while
// the key is neither lost nor moved back (a Redis restart that loses
// writes, a failover to a lagging replica, eviction, deletion): a run time
// after the value it falls back to can then run again. A claimed run time is
// never retried. A Redis failure skips the run.
func (s *Scheduler) claim(ctx context.Context, j scheduled, tick time.Time) bool {
	ok, claimed, err := redisx.Advance(ctx, s.client, "cron:last:"+j.name, tick.Unix())
	switch {
	case err != nil:
		slog.ErrorContext(ctx, "cron job skipped", "job", j.name, "tick", tick, "reason", "claim failed", "error", err)
	case ok:
		return true
	case claimed > time.Now().Unix():
		// Claimed from a clock ahead of this one: the job stays skipped until
		// then, unless the key is deleted.
		slog.WarnContext(ctx, "cron job skipped", "job", j.name, "tick", tick,
			"reason", "a later run time, ahead of this replica's clock, was claimed", "claimed", claimed)
	default:
		slog.DebugContext(ctx, "cron job skipped", "job", j.name, "tick", tick, "reason", "this or a later run time was claimed")
	}
	return false
}
