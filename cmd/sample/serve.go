package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/redis/go-redis/v9"

	"github.com/hongling2511/corekit/app"
	"github.com/hongling2511/corekit/auth"
	samplev1 "github.com/hongling2511/corekit/cmd/sample/gen/sample/v1"
	"github.com/hongling2511/corekit/db"
	"github.com/hongling2511/corekit/grpcx"
	"github.com/hongling2511/corekit/httpx"
	"github.com/hongling2511/corekit/log"
	"github.com/hongling2511/corekit/middleware"
	"github.com/hongling2511/corekit/obs"
	"github.com/hongling2511/corekit/redisx"
	"github.com/hongling2511/corekit/worker"
)

// `serve` runs the management server, the HTTP server and, after them, a
// placeholder component; the users live in the database db.dsn names.
// With redis.addr set, user reads go through a Redis cache, /readyz
// checks Redis and the task routes queue tasks there; with_worker also
// runs the task worker, before the HTTP server, and with_cron the
// scheduler, after it. Environment variables read by serve alone make the
// placeholder demonstrate the shutdown behaviour and add demo readiness
// checks; they are not configuration keys.
const (
	demoFailEnv = "SAMPLE_DEMO_FAIL" // a duration: the second component fails this long after starting
	demoHangEnv = "SAMPLE_DEMO_HANG" // true: the second component's Stop never returns
	// name:ok|fail|hang|panic,...: readiness checks that always pass, always
	// fail, never return or panic, in place of the database and Redis checks of later stages.
	demoChecksEnv = "SAMPLE_DEMO_CHECKS"
)

// authzChannel is the Redis channel that tells the instances sharing the
// database that the authorization rules have changed.
const authzChannel = "sample:authz:changed"

type demoCheck struct {
	name  string
	check func(context.Context) error
}

// demoChecks returns the readiness checks the demo variable declares.
func demoChecks() ([]demoCheck, error) {
	v := os.Getenv(demoChecksEnv)
	if v == "" {
		return nil, nil
	}
	var checks []demoCheck
	for _, item := range strings.Split(v, ",") {
		name, result, _ := strings.Cut(item, ":")
		c := demoCheck{name: name}
		switch result {
		case "ok":
			c.check = func(context.Context) error { return nil }
		case "fail":
			c.check = func(context.Context) error { return errors.New("demo check failed") }
		case "hang": // ignores its context: only the server-side deadline ends the probe
			c.check = func(ctx context.Context) error {
				slog.InfoContext(ctx, "demo check running", "check", name)
				select {}
			}
		case "panic":
			c.check = func(context.Context) error { panic("demo check panic") }
		}
		if name == "" || c.check == nil {
			return nil, fmt.Errorf("%s: invalid item %q, want name:ok, name:fail, name:hang or name:panic", demoChecksEnv, item)
		}
		checks = append(checks, c)
	}
	return checks, nil
}

func serveCommand(opts *Options) app.Command {
	return app.Command{
		Name:  "serve",
		Short: "Run the service until SIGINT or SIGTERM",
		Run: func(ctx context.Context) error {
			if opts.WithWorker && opts.Redis.Addr == "" {
				return errNoRedis
			}
			second, err := demoPlaceholder("second")
			if err != nil {
				return err
			}
			checks, err := demoChecks()
			if err != nil {
				return err
			}
			demo, err := demoRoutes()
			if err != nil {
				return err
			}
			tracer, err := obs.NewTracer(ctx, &opts.Tracing, "sample")
			if err != nil {
				return err
			}
			database, err := db.Open(ctx, &opts.DB, tracer)
			if err != nil {
				return err
			}
			tx := db.NewTxManager(database)
			dbUsers := newUserDBStore(tx)
			var store userStore = dbUsers
			// One Redis client, one connection pool, for the process: the cache,
			// the task queue and the readiness check borrow it.
			var rdb *redis.Client
			if opts.Redis.Addr != "" {
				rdb = redisx.New(&opts.Redis, tracer)
				store = newCachedUserStore(store, rdb)
			}
			secretStore := newSecretDBStore(tx)
			userSvc := newUserService(tx, store, dbUsers, secretStore)
			users := &userHandler{svc: userSvc}
			secrets := &secretHandler{svc: newSecretService(tx, dbUsers, secretStore)}
			var tasks *taskHandler
			if rdb != nil {
				tasks = &taskHandler{users: userSvc, queue: worker.NewClient(&opts.Worker, rdb, tracer)}
			}
			// Authentication, and the routes that hand out tokens, only with
			// the auth middleware: Options.Validate then ensured the key.
			var logins *authHandler
			var strategy auth.Strategy // nil: calls are not authenticated
			if opts.authEnabled() {
				jwt, err := auth.NewJWT(&opts.Auth.JWT)
				if err != nil {
					return err
				}
				logins = &authHandler{users: userSvc, jwt: jwt}
				if strategy, err = opts.strategies.Build(auth.Deps{Passwords: userSvc.CheckPassword, APIKeys: apiKeys(secretStore)}); err != nil {
					return err
				}
				opts.middlewares.SetAuthenticator(func(ctx context.Context, r *http.Request) (context.Context, error) {
					return auth.Authenticate(ctx, r, strategy)
				}, publicRoutes...) // the routes that hand out tokens stay open
			}
			// Authorization, after authentication, with the rules the database
			// holds, kept in memory; its routes change them, and the syncer
			// loads the changes other instances make: at once when Redis
			// tells of them, else at the next reload.
			var authzRules *authzHandler
			var authzSync *auth.Syncer
			if opts.authzEnabled() {
				authorizer, err := auth.NewCasbin(ctx, &opts.Authz)
				if err != nil {
					return err
				}
				var changes auth.Changes
				var notify func(ctx context.Context) error
				if rdb != nil {
					n := redisx.NewNotifier(rdb, authzChannel)
					changes, notify = n, n.Notify
				}
				svc := newAuthzService(tx, newAuthzRuleDBStore(tx), authorizer, notify)
				if err := svc.Load(ctx); err != nil {
					return err
				}
				authzSync = auth.NewSyncer(&opts.Authz, func(ctx context.Context) error {
					// A trace of its own, like a job's run.
					ctx, traceID, end := tracer.StartServerSpan(ctx, "authz reload", nil)
					defer end()
					return svc.Load(log.WithTraceID(ctx, traceID))
				}, changes)
				opts.authorizer = authorizer
				authzRules = &authzHandler{svc: svc, authorizer: authorizer, fail: httpx.Fail}
			}
			optional, err := opts.middlewares.Build(httpx.Fail)
			if err != nil {
				return err
			}
			metrics := obs.NewMetrics()
			server := httpx.New(&opts.HTTP, tracer, metrics, func(r gin.IRouter) {
				if logins != nil {
					logins.routes(r)
				}
				if authzRules != nil {
					authzRules.routes(r)
				}
				users.routes(r)
				secrets.routes(r)
				if tasks != nil {
					tasks.routes(r)
				}
				if demo {
					addDemoRoutes(r)
					if tasks != nil {
						tasks.addDemoTaskRoute(r)
					}
				}
			}, optional...)
			// The tracer and the management server start first and stop last:
			// probes and metrics answer while the others drain, and the last
			// spans are flushed after them, all within shutdown.timeout.
			admin := obs.NewAdmin(&opts.Admin, metrics)
			admin.AddReadinessCheck("db", func(ctx context.Context) error { return db.Ping(ctx, database) })
			if rdb != nil {
				admin.AddReadinessCheck("redis", func(ctx context.Context) error { return redisx.Ping(ctx, rdb) })
			}
			for _, c := range checks {
				admin.AddReadinessCheck(c.name, c.check)
			}
			components := []app.Component{tracer, admin}
			if opts.WithWorker {
				// The worker starts before the HTTP server and stops after it:
				// the tasks its last requests queue can still run.
				components = append(components, newWorker(opts, rdb, tracer, metrics, demo))
			}
			if authzSync != nil {
				components = append(components, authzSync) // stops after the servers it serves
			}
			components = append(components, server)
			if opts.GRPC.Enabled() {
				// The gRPC server serves the same service layer as the HTTP
				// server, beside it, and authenticates calls with the same
				// strategy when the auth middleware is enabled.
				rpc := grpcx.New(&opts.GRPC, tracer, metrics, strategy)
				samplev1.RegisterUserServiceServer(rpc, &userGRPC{svc: userSvc})
				if demo {
					samplev1.RegisterDemoServiceServer(rpc, demoGRPC{})
				}
				components = append(components, rpc)
			}
			if opts.WithCron {
				scheduler, err := newScheduler(opts, rdb, tracer, metrics, tx)
				if err != nil {
					return err
				}
				components = append(components, scheduler)
			}
			// The drain runs last so it stops first: /readyz fails at once and
			// the others keep serving through the drain window.
			components = append(components, second, admin.Drain(opts.Shutdown.DrainWindow))
			if err := app.RunComponents(ctx, opts.Shutdown.Timeout, components...); err != nil {
				// The connections go with the process: a worker or job run
				// given up at the timeout may still be using the Redis client.
				return err
			}
			if rdb != nil {
				_ = rdb.Close() // every component borrowing it has stopped
			}
			// After a clean stop no statement is in flight: Close returns at once.
			return db.Close(context.WithoutCancel(ctx), database)
		},
	}
}

// servedBy is the sample's own optional middleware: it names the service in
// the X-Served-By response header.
func servedBy(middleware.FailFunc) gin.HandlerFunc {
	return func(c *gin.Context) {
		c.Header("X-Served-By", "sample")
		c.Next()
	}
}

// demoPlaceholder returns a placeholder configured by the demo variables.
func demoPlaceholder(name string) (*placeholder, error) {
	p := &placeholder{name: name}
	if v := os.Getenv(demoFailEnv); v != "" {
		d, err := time.ParseDuration(v)
		if err != nil || d <= 0 {
			return nil, fmt.Errorf("%s: invalid value %q, want a positive duration", demoFailEnv, v)
		}
		p.fail = d
	}
	if v := os.Getenv(demoHangEnv); v != "" {
		hang, err := strconv.ParseBool(v)
		if err != nil {
			return nil, fmt.Errorf("%s: invalid value %q, want true or false", demoHangEnv, v)
		}
		p.hang = hang
	}
	return p, nil
}

// placeholder is a component that does nothing until it is stopped.
type placeholder struct {
	name string
	fail time.Duration // fail this long after starting; 0 never
	hang bool          // Stop never returns
}

func (p *placeholder) Name() string { return p.name }

func (p *placeholder) Start(ctx context.Context) error {
	var fail <-chan time.Time
	if p.fail > 0 {
		fail = time.After(p.fail)
	}
	select {
	case <-ctx.Done():
		return nil
	case <-fail:
		return errors.New("demo failure")
	}
}

func (p *placeholder) Stop(context.Context) error {
	if p.hang {
		select {} // never returns: the shutdown timeout must end the process
	}
	return nil
}
