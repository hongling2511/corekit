// Command sample is the corekit sample binary. Its options object composes
// the library's log, shutdown, HTTP, middleware, management, tracing,
// database and Redis options blocks with fields of its own.
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/redis/go-redis/v9"
	"github.com/spf13/pflag"

	"github.com/hongling2511/corekit/app"
	"github.com/hongling2511/corekit/db"
	"github.com/hongling2511/corekit/errx"
	"github.com/hongling2511/corekit/httpx"
	"github.com/hongling2511/corekit/log"
	"github.com/hongling2511/corekit/middleware"
	"github.com/hongling2511/corekit/obs"
	"github.com/hongling2511/corekit/redisx"
)

// docs/errcodes.md is exported from the registry; a test fails when it is stale.
//go:generate sh ../../scripts/gen-errcodes.sh ../../docs/errcodes.md

// ErrUserNotFound is one of the sample's business error codes (service 11).
var ErrUserNotFound = errx.Register(110001, http.StatusNotFound, "user not found")

// ErrSecretNotFound is the error of a secret ID that names no secret.
var ErrSecretNotFound = errx.Register(110002, http.StatusNotFound, "secret not found")

// Options is the sample's options object.
type Options struct {
	Log        log.Options         `mapstructure:"log"`
	Shutdown   app.ShutdownOptions `mapstructure:"shutdown"`
	HTTP       httpx.Options       `mapstructure:"http"`
	Middleware middleware.Options  `mapstructure:"middleware"`
	Admin      obs.AdminOptions    `mapstructure:"admin"`
	Tracing    obs.TracingOptions  `mapstructure:"tracing"`
	DB         db.Options          `mapstructure:"db"`
	Redis      redisx.Options      `mapstructure:"redis"`
	Token      string              `mapstructure:"token" secret:"true"` // a secret, redacted when printed
	Labels     map[string]string   `mapstructure:"labels"`              // free-form name/value pairs, set in the config file

	middlewares *middleware.Registry // the optional middlewares; checks middleware.enabled
}

func newOptions() *Options {
	o := &Options{
		Log:        *log.NewOptions(),
		Shutdown:   *app.NewShutdownOptions(),
		HTTP:       *httpx.NewOptions(),
		Middleware: *middleware.NewOptions(),
		Admin:      *obs.NewAdminOptions(),
		Tracing:    *obs.NewTracingOptions(),
		DB:         *db.NewOptions(),
		Redis:      *redisx.NewOptions(),
	}
	o.middlewares = middleware.NewRegistry(&o.Middleware)
	o.middlewares.Register("served_by", servedBy)
	return o
}

func (o *Options) AddFlags(fs *pflag.FlagSet) {
	o.Log.AddFlags(fs)
	o.Shutdown.AddFlags(fs)
	o.HTTP.AddFlags(fs)
	o.Middleware.AddFlags(fs)
	o.Admin.AddFlags(fs)
	o.Tracing.AddFlags(fs)
	o.DB.AddFlags(fs)
	o.Redis.AddFlags(fs)
	fs.StringVar(&o.Token, "token", o.Token, "API token")
}

func (o *Options) Complete() error {
	return errors.Join(o.Log.Complete(), o.Shutdown.Complete(), o.HTTP.Complete(), o.Middleware.Complete(), o.Admin.Complete(), o.Tracing.Complete(),
		o.DB.Complete(), o.Redis.Complete())
}

func (o *Options) Validate() error {
	return errors.Join(o.Log.Validate(), o.Shutdown.Validate(), o.HTTP.Validate(), o.Middleware.Validate(), o.middlewares.Validate(),
		o.Admin.Validate(), o.Tracing.Validate(), o.DB.Validate(), o.Redis.Validate())
}

// Logging hands the log options block to the start-up pipeline.
func (o *Options) Logging() *log.Options { return &o.Log }

func main() {
	// gin's debug mode would print route tables to stdout, where the JSON logs go.
	gin.SetMode(gin.ReleaseMode)
	// go-redis logs plain text to stderr unless told otherwise; send it to
	// the process log, set up by the start-up pipeline.
	redis.SetLogger(redisLogger{})
	opts := newOptions()
	os.Exit(app.New("sample", opts, serveCommand(opts), migrateCommand(opts)).Run(context.Background(), os.Args[1:]))
}

// redisLogger hands go-redis's log lines, such as a pool that fails to
// dial, to the default slog logger as "redis client" warnings.
type redisLogger struct{}

func (redisLogger) Printf(ctx context.Context, format string, v ...any) {
	slog.WarnContext(ctx, "redis client", "detail", strings.TrimPrefix(fmt.Sprintf(format, v...), "redis: "))
}
