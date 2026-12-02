// Package redisx hands a program an initialized go-redis client, the one
// connection pool its cache, locks and queues share. The client is
// go-redis's own *redis.Client: go-redis is one of the third-party types
// corekit's public API exposes.
package redisx

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strings"

	"github.com/redis/go-redis/v9"
	"github.com/spf13/pflag"
)

// Options is the Redis options block. Embed it in an options object under
// the key "redis"; its flags are --redis.addr, --redis.password, --redis.db
// and --redis.pool_size. An empty address means the program uses no Redis.
type Options struct {
	Addr     string `mapstructure:"addr"`                   // server address, host:port; empty for no Redis
	Password string `mapstructure:"password" secret:"true"` // AUTH password, redacted when printed
	DB       int    `mapstructure:"db"`                     // database number
	PoolSize int    `mapstructure:"pool_size"`              // base number of pooled connections, exceeded when busy; 0 is 10 per CPU
}

// NewOptions returns the default Redis options: no server, database 0, the
// go-redis default pool size.
func NewOptions() *Options { return &Options{} }

// AddFlags declares the block's flags on fs.
func (o *Options) AddFlags(fs *pflag.FlagSet) {
	fs.StringVar(&o.Addr, "redis.addr", o.Addr, "Redis server address, host:port; empty uses no Redis")
	fs.StringVar(&o.Password, "redis.password", o.Password, "Redis password")
	fs.IntVar(&o.DB, "redis.db", o.DB, "Redis database number")
	fs.IntVar(&o.PoolSize, "redis.pool_size", o.PoolSize, "base number of pooled Redis connections, exceeded when they are all busy; 0 is 10 per CPU")
}

// Complete does nothing; the block has no derived fields.
func (o *Options) Complete() error { return nil }

// Validate reports every invalid value, naming its key.
func (o *Options) Validate() error {
	var errs []error
	if o.Addr != "" {
		if _, port, err := net.SplitHostPort(o.Addr); err != nil || port == "" {
			errs = append(errs, fmt.Errorf("redis.addr: invalid value %q, want host:port", o.Addr))
		}
	}
	if o.DB < 0 {
		errs = append(errs, fmt.Errorf("redis.db: invalid value %d, want 0 or more", o.DB))
	}
	if o.PoolSize < 0 {
		errs = append(errs, fmt.Errorf("redis.pool_size: invalid value %d, want 0 or more", o.PoolSize))
	}
	return errors.Join(errs...)
}

// Tracer starts the client span of one call to a dependency.
type Tracer interface {
	// StartClientSpan starts a client span named name, a child of the
	// span ctx carries. It returns ctx carrying the span and the function
	// that ends it, recording a non-nil err as the call's failure and attrs
	// as the span's attributes.
	StartClientSpan(ctx context.Context, name string) (context.Context, func(err error, attrs map[string]string))
	// HasSpan reports whether ctx carries a span to start the client span under.
	HasSpan(ctx context.Context) bool
}

// Client is go-redis's client, the type New returns. Code that borrows the
// program's client, such as worker and cron, names it as redisx.Client
// without importing go-redis.
type Client = redis.Client

// New returns a client configured by opts whose calls are spans started
// with tracer: "redis GET", "redis SET", and so on, "redis PIPELINE" for a
// pipeline, children of the span the call's context carries. The calls made
// with a context that carries no span, such as a task queue's polling, and
// the readiness check Ping are not traced: each would start a trace of its
// own. It does not connect:
// connections are opened on first use. Every call honours its context's deadline and cancellation. Close the
// client once the program is done with it.
func New(opts *Options, tracer Tracer) *Client {
	c := redis.NewClient(&redis.Options{
		Addr:                  opts.Addr,
		Password:              opts.Password,
		DB:                    opts.DB,
		PoolSize:              opts.PoolSize,
		ContextTimeoutEnabled: true,
	})
	c.AddHook(tracingHook{tracer})
	return c
}

// tracingHook makes every command and pipeline a client span.
type tracingHook struct{ tracer Tracer }

func (tracingHook) DialHook(next redis.DialHook) redis.DialHook { return next }

func (h tracingHook) ProcessHook(next redis.ProcessHook) redis.ProcessHook {
	return func(ctx context.Context, cmd redis.Cmder) error {
		if !h.traced(ctx) {
			return next(ctx, cmd)
		}
		op := strings.ToUpper(cmd.Name())
		ctx, end := h.tracer.StartClientSpan(ctx, "redis "+op)
		err := next(ctx, cmd)
		end(callErr(err), spanAttrs(op))
		return err
	}
}

func (h tracingHook) ProcessPipelineHook(next redis.ProcessPipelineHook) redis.ProcessPipelineHook {
	return func(ctx context.Context, cmds []redis.Cmder) error {
		if !h.traced(ctx) {
			return next(ctx, cmds) // a connection's handshake is a pipeline too
		}
		ctx, end := h.tracer.StartClientSpan(ctx, "redis PIPELINE")
		err := next(ctx, cmds)
		end(callErr(err), spanAttrs("PIPELINE"))
		return err
	}
}

func spanAttrs(op string) map[string]string {
	return map[string]string{"db.system.name": "redis", "db.operation.name": op}
}

// callErr returns err, or nil for a missing key, which is an answer rather
// than a failure.
func callErr(err error) error {
	if errors.Is(err, redis.Nil) {
		return nil
	}
	return err
}

// untracedKey marks a context whose calls are not traced.
type untracedKey struct{}

// traced reports whether the calls made with ctx are spans: those made
// under a span, such as a request's or a task's, but not Ping.
func (h tracingHook) traced(ctx context.Context) bool {
	return ctx.Value(untracedKey{}) == nil && h.tracer.HasSpan(ctx)
}

// Ping reports whether the server of client answers within ctx; register
// it as the "redis" readiness check. It is not traced: every probe would
// otherwise start a trace of its own.
func Ping(ctx context.Context, client *Client) error {
	return client.Ping(context.WithValue(ctx, untracedKey{}, true)).Err()
}

// advanceScript sets KEYS[1] to ARGV[1] unless it already holds that number
// or a greater one, and returns {1 if set, the number KEYS[1] holds}.
var advanceScript = redis.NewScript(`
local current = tonumber(redis.call('GET', KEYS[1]))
local value = tonumber(ARGV[1])
if current and current >= value then
  return {0, current}
end
redis.call('SET', KEYS[1], ARGV[1])
return {1, value}
`)

// maxExactInt is the largest integer Redis Lua numbers, doubles, hold
// exactly.
const maxExactInt = 1<<53 - 1

// Advance moves the number at key forward to value, atomically, and reports
// whether it did, with the number key holds afterwards: it does not when
// key already holds value or a greater number. cron claims each run time
// of a job with it, at most once across the processes sharing the server
// while the key is neither lost nor moved back. The key never expires. A
// value beyond ±2^53-1 is an error.
func Advance(ctx context.Context, client *Client, key string, value int64) (advanced bool, current int64, err error) {
	if value > maxExactInt || value < -maxExactInt {
		return false, 0, fmt.Errorf("redisx: advance %s to %d: beyond ±2^53-1, which Redis Lua numbers hold exactly", key, value)
	}
	res, err := advanceScript.Run(ctx, client, []string{key}, value).Int64Slice()
	if err != nil {
		return false, 0, err
	}
	return res[0] == 1, res[1], nil
}
