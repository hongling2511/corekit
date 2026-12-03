// Command sample is the corekit sample binary. Its options object composes
// the library's log, shutdown, HTTP, gRPC, middleware, authentication,
// management, tracing, database, Redis, task worker and scheduler options
// blocks with fields of its own.
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"slices"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/redis/go-redis/v9"
	"github.com/spf13/pflag"

	"github.com/hongling2511/corekit/app"
	"github.com/hongling2511/corekit/auth"
	"github.com/hongling2511/corekit/cron"
	"github.com/hongling2511/corekit/db"
	"github.com/hongling2511/corekit/errx"
	"github.com/hongling2511/corekit/grpcx"
	"github.com/hongling2511/corekit/httpx"
	"github.com/hongling2511/corekit/log"
	"github.com/hongling2511/corekit/middleware"
	"github.com/hongling2511/corekit/obs"
	"github.com/hongling2511/corekit/redisx"
	"github.com/hongling2511/corekit/worker"
)

// docs/errcodes.md is exported from the registry; a test fails when it is stale.
//go:generate sh ../../scripts/gen-errcodes.sh ../../docs/errcodes.md

// ErrUserNotFound is one of the sample's business error codes (service 11).
var ErrUserNotFound = errx.Register(110001, http.StatusNotFound, "user not found")

// ErrSecretNotFound is the error of a secret ID that names no secret.
var ErrSecretNotFound = errx.Register(110002, http.StatusNotFound, "secret not found")

// Options is the sample's options object. The start-up pipeline declares,
// completes and validates its blocks; its own methods cover only the token,
// with_cron and the JWT key auth needs.
type Options struct {
	Log        log.Options         `mapstructure:"log"`
	Shutdown   app.ShutdownOptions `mapstructure:"shutdown"`
	HTTP       httpx.Options       `mapstructure:"http"`
	GRPC       grpcx.Options       `mapstructure:"grpc"`
	Middleware middleware.Options  `mapstructure:"middleware"`
	Auth       auth.Options        `mapstructure:"auth"`
	Admin      obs.AdminOptions    `mapstructure:"admin"`
	Tracing    obs.TracingOptions  `mapstructure:"tracing"`
	DB         db.Options          `mapstructure:"db"`
	Redis      redisx.Options      `mapstructure:"redis"`
	Worker     worker.Options      `mapstructure:"worker"`
	Cron       cron.Options        `mapstructure:"cron"`
	WithWorker bool                `mapstructure:"with_worker"`         // serve also runs the task worker, in the same process
	WithCron   bool                `mapstructure:"with_cron"`           // serve also runs the scheduler, as cron does
	Token      string              `mapstructure:"token" secret:"true"` // a secret, redacted when printed
	Labels     map[string]string   `mapstructure:"labels"`              // free-form name/value pairs, set in the config file

	middlewares *middleware.Registry // the optional middlewares; the middleware block checks middleware.enabled against it
	strategies  *auth.Registry       // the authentication strategies; the auth block checks auth.strategy against it
	jobs        *cron.Registry       // the scheduled jobs; the cron block checks cron.jobs against it
}

func newOptions() *Options {
	o := &Options{
		Log:        *log.NewOptions(),
		Shutdown:   *app.NewShutdownOptions(),
		HTTP:       *httpx.NewOptions(),
		GRPC:       *grpcx.NewOptions(),
		Middleware: *middleware.NewOptions(),
		Auth:       *auth.NewOptions(),
		Admin:      *obs.NewAdminOptions(),
		Tracing:    *obs.NewTracingOptions(),
		DB:         *db.NewOptions(),
		Redis:      *redisx.NewOptions(),
		Worker:     *worker.NewOptions(),
		Cron:       *cron.NewOptions(),
	}
	o.middlewares = middleware.NewRegistry(&o.Middleware)
	o.middlewares.Register("served_by", servedBy)
	o.strategies = auth.NewRegistry(&o.Auth)
	o.jobs = cron.NewRegistry(&o.Cron)
	registerJobs(o.jobs)
	return o
}

func (o *Options) AddFlags(fs *pflag.FlagSet) {
	fs.StringVar(&o.Token, "token", o.Token, "API token")
	fs.BoolVar(&o.WithWorker, "with_worker", o.WithWorker, "serve also runs the task worker in the same process; needs redis.addr")
	fs.BoolVar(&o.WithCron, "with_cron", o.WithCron, "serve also runs the scheduled jobs, as the cron subcommand does; needs redis.addr")
}

func (o *Options) Complete() error { return nil }

// Validate reports with_cron without redis.addr: the scheduler's job
// claims live in Redis; and requires auth.jwt.key once the auth middleware
// is enabled: the login route issues tokens with it. Without auth no key is
// needed.
func (o *Options) Validate() error {
	var errs []error
	if o.WithCron && o.Redis.Addr == "" {
		errs = append(errs, errors.New("with_cron: needs redis.addr, where the job claims live"))
	}
	if o.authEnabled() && o.Auth.JWT.Key == "" {
		errs = append(errs, errors.New("auth.jwt.key: must be set when middleware.enabled includes auth; the login route issues tokens with it"))
	}
	return errors.Join(errs...)
}

// authEnabled tells whether the auth middleware is enabled.
func (o *Options) authEnabled() bool { return slices.Contains(o.Middleware.Enabled, "auth") }

// Logging hands the log options block to the start-up pipeline.
func (o *Options) Logging() *log.Options { return &o.Log }

func main() {
	// gin's debug mode would print route tables to stdout, where the JSON logs go.
	gin.SetMode(gin.ReleaseMode)
	// go-redis logs plain text to stderr unless told otherwise; send it to
	// the process log, set up by the start-up pipeline.
	redis.SetLogger(redisLogger{})
	opts := newOptions()
	os.Exit(app.New("sample", opts, serveCommand(opts), workerCommand(opts), cronCommand(opts), migrateCommand(opts)).Run(context.Background(), os.Args[1:]))
}

// redisLogger hands go-redis's log lines, such as a pool that fails to
// dial, to the default slog logger as "redis client" warnings.
type redisLogger struct{}

func (redisLogger) Printf(ctx context.Context, format string, v ...any) {
	slog.WarnContext(ctx, "redis client", "detail", strings.TrimPrefix(fmt.Sprintf(format, v...), "redis: "))
}
