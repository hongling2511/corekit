package worker

import (
	"errors"
	"fmt"
	"time"

	"github.com/spf13/pflag"
)

// Options is the task worker options block. Embed it in an options object
// under the key "worker"; its flags are --worker.concurrency,
// --worker.max_retry, --worker.retry_delay and --worker.timeout.
//
// A Server reads concurrency and retry_delay. A Client reads max_retry and
// timeout and stores them with each task it queues, so they are those of
// the process that queued the task.
type Options struct {
	Concurrency int           `mapstructure:"concurrency"` // tasks one worker runs at a time
	MaxRetry    int           `mapstructure:"max_retry"`   // retries after a failed run before the task is dead; 0 never retries
	RetryDelay  time.Duration `mapstructure:"retry_delay"` // wait before the first retry, doubled for each later one up to an hour
	Timeout     time.Duration `mapstructure:"timeout"`     // the deadline of one run's context, rounded up to whole seconds
}

// NewOptions returns the default worker options: 10 tasks at a time, 5
// retries starting 1s after the failure, a 10m timeout.
func NewOptions() *Options {
	return &Options{Concurrency: 10, MaxRetry: 5, RetryDelay: time.Second, Timeout: 10 * time.Minute}
}

// AddFlags declares the block's flags on fs.
func (o *Options) AddFlags(fs *pflag.FlagSet) {
	fs.IntVar(&o.Concurrency, "worker.concurrency", o.Concurrency, "tasks a worker runs at a time")
	fs.IntVar(&o.MaxRetry, "worker.max_retry", o.MaxRetry, "retries after a failed task run before the task goes to the dead letter queue; 0 never retries")
	fs.DurationVar(&o.RetryDelay, "worker.retry_delay", o.RetryDelay, "wait before the first retry of a failed task, doubled for each later retry up to an hour, such as 1s")
	fs.DurationVar(&o.Timeout, "worker.timeout", o.Timeout, "upper bound for one run of a task, rounded up to whole seconds, such as 10m")
}

// Complete does nothing; the block has no derived fields.
func (o *Options) Complete() error { return nil }

// Validate reports every invalid value, naming its key.
func (o *Options) Validate() error {
	var errs []error
	if o.Concurrency < 1 {
		errs = append(errs, fmt.Errorf("worker.concurrency: invalid value %d, want 1 or more", o.Concurrency))
	}
	if o.MaxRetry < 0 {
		errs = append(errs, fmt.Errorf("worker.max_retry: invalid value %d, want 0 or more", o.MaxRetry))
	}
	if o.RetryDelay <= 0 {
		errs = append(errs, fmt.Errorf("worker.retry_delay: invalid value %s, want a positive duration", o.RetryDelay))
	}
	if o.Timeout <= 0 {
		errs = append(errs, fmt.Errorf("worker.timeout: invalid value %s, want a positive duration", o.Timeout))
	}
	return errors.Join(errs...)
}
