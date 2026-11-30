# corekit

An importable Go library for building backend services (module `github.com/hongling2511/corekit`). See issue #1 for the full spec. Versions stay at `v0.x` with no API stability promise.

## Layers

The library is organised in three layers. Imports may only point downward: role → capability → foundation.

| Layer | Packages | May import |
|---|---|---|
| Role | `httpx` `grpcx` `worker` `cron` | capability, foundation, third-party libraries; not another role package |
| Capability | `middleware` `auth` `db` `redisx` `obs` | foundation, third-party libraries; not the role layer, not another capability package |
| Foundation | `app` `config` `log` `errx` `version` | the standard library and `cobra`, `pflag` only, plus `viper` inside `config`; `app` also imports the other four foundation packages and `golang.org/x/sync/errgroup` |

`testkit` (integration test support) sits outside the layers: only tests import it.

Within the foundation layer, `config`, `log`, `errx` and `version` do not import each other or `app`, even in their tests, so each one can be used on its own. Each may import only the standard library, exactly `cobra` and `pflag` (and `viper`, in `config` only), and its own subpackages; tests may also use testify. Only `app`, the start-up pipeline, imports the other four to assemble them. `app` also holds the lifecycle runner, which uses exactly `golang.org/x/sync/errgroup` (no other `golang.org/x/sync` package), as the spec prescribes. Every package may import its own subpackages.

Heavy dependencies such as gin, gorm, go-redis, casbin and asynq belong to the capability and role packages that need them, never to the foundation layer. gin appears only in `middleware`, `httpx` and HTTP handlers; OpenTelemetry and Prometheus only in `obs`; gorm only in `db` and in store implementations, goose only in `db`; go-redis only in `redisx` and the code using the client it builds (the sample); testcontainers only in `testkit`, which only tests import; the sample's service layer (`cmd/sample/user_service.go`) imports neither gin nor `net/http`, nor gorm nor `db`: it reaches users through its store interface.

`make lint` enforces these rules with golangci-lint's `depguard` (see `.golangci.yml`). Packages without code yet are placeholders until their stages land.

## Build entry

| Target | What it does |
|---|---|
| `make build` | `go build ./...` |
| `make test` | `go test -race ./...`; the integration tests start MySQL and Redis in containers, so it needs a Docker daemon |
| `make lint` | golangci-lint (linters, `depguard` layering, `gofumpt` formatting) and `govulncheck` |
| `make gen` | `go generate ./...`; regenerates `docs/errcodes.md` from the sample's error code registry and the sample's store mock (`go tool mockgen`, pinned in `go.mod`) |
| `make run` | `go run ./cmd/sample serve`: the sample service (HTTP API on `http.addr`, default `:8080`, management port on `admin.addr`, default `:8081`, plus a placeholder component), until SIGINT or SIGTERM; set `SAMPLE_DB_DSN` to a MySQL database first brought up to date with `go run ./cmd/sample migrate` |
| `make docker` | no-op until there is an image to build |

`serve` opens the database (and, with `redis.addr` set, connects to Redis, see [Redis](#redis)), then runs the tracer (`tracing`), the management server component (`admin`), the HTTP server component (`http`), a placeholder component (`second`) and the drain (`drain`), and stops them in reverse start order within `shutdown.timeout` (default `30s`; `config print` and the start-up log show durations in nanoseconds, such as `30000000000`); requests in flight finish before the HTTP server stops. To demonstrate the failure paths, `serve` reads four variables that only it uses: `SAMPLE_DEMO_FAIL=200ms` makes the placeholder fail after that long, `SAMPLE_DEMO_HANG=true` makes it hang when stopped, `SAMPLE_DEMO_ROUTES=true` adds `/demo/error` (an unregistered error), `/demo/panic`, `/demo/late?fail=error|panic` (a failure after the response is written) and `/demo/slow?wait=300ms`, and `SAMPLE_DEMO_CHECKS=db:ok,redis:fail,cache:hang` registers readiness checks that always pass, always fail or never return, besides the real `db` check.

## Database

`db` opens the connection pool (gorm over MySQL) from the `db.*` options block: `db.dsn` (a secret, redacted when printed; required by the subcommands that use the database, not by the others), `db.max_open_conns` (default `100`), `db.max_idle_conns` (`10`), `db.conn_max_lifetime` (`1h`), `db.conn_max_idle_time` (`10m`) and `db.slow_threshold` (`200ms`). `db.Open` does not contact the server, so a database that is down shows in readiness rather than as a start-up failure. Every statement is logged through slog with the context's `trace_id`, with placeholders and never values: `sql` at debug level, `slow sql` at warn level with `slow: true` when it takes longer than `db.slow_threshold`, `sql failed` at error level. Every call is a client span (`db.query`, `db.create`, ...) in the request's trace. `db.Ping` is the readiness check: `serve` registers it as `db`, so `/readyz` fails while the database is unreachable and `/livez` stays up.

The sample's users live in MySQL, layered handler → service → store. The store interface (`userStore`) belongs to the sample, not the library; the sample implements it over gorm (`userDBStore`), in memory for the service's unit tests (`fakeUserStore`), and generates a mock from it (`go generate`). Dependencies go through constructors; there is no package-level store. The store returns database failures as `100005 database error`, so no SQL reaches a response; the details go to the log. A call cut short by the request's own context is not a database failure: it goes up unchanged, so with the `timeout` middleware it answers `100008 request timed out` (504). User IDs are canonical: `/users/01` names no user.

`sample migrate --db.dsn=...` brings the database to the latest version with the goose SQL files in `cmd/sample/migrations`, embedded in the binary (`db.Migrate`); it runs the same start-up pipeline as every subcommand and is safe to run again. Run it before `serve`, as a step of its own in the deployment (a job or init step), never from every replica: migrations of one database must run one at a time, and `migrate` takes no lock to serialise concurrent runs.

`testkit` is the test support: `StartMySQL` runs MySQL in a container (`NewDatabase` gives each test a fresh database, `Stop` simulates an outage), `Start` and `Run` run the program under test as a subprocess and read its JSON log lines, and `Do`, `AssertOK` and `AssertFail` check the response envelope, every field present (`code` a number, `data` possibly null). Its I/O functions take a context first and stop when it is done. The store's database implementation is tested on real MySQL, the service on the fake; both suites run in `make test`.

## HTTP

Every response, success or failure, is the envelope `{"code", "message", "data", "trace_id"}` with a semantic HTTP status. Handlers answer only through `httpx.OK` / `httpx.List` (data `{"items": [...], "total": n}`) and `httpx.Fail`, which translates any error with `errx`; an unregistered error answers as `100001 internal error` and its details go only to the log. A JSON body must be one complete document (`100002` otherwise). Panics, unmatched routes, including paths gin would otherwise redirect such as `/users/` (`100006 route not found`, or `100007 method not allowed` with 405 when only the method does not match) and bind failures (`100002`) use the same envelope. A failure with the request context's cancellation after the client has gone away answers as `100010 client closed request` with 499, logged as a warning rather than an error; a cancellation from the server side (a middleware's own context, a cancel cause, the server closing at once) stays `100001`; once the server is closing at once, a failure from then on stays `100001` even if its client went away too. Known limits, accepted because net/http cancels the request context the same way, with no cause, in each (details on `clientGone` in `httpx/server.go`): a client that half-closes (closes only its sending side and still reads the answer); `http.read_timeout` cutting off a slow upload the handler is reading (the read itself fails, and `httpx.Bind` turns that into `100002`, but a later failure with the request's cancellation answers 499); and a program that serves the server through its own `http.Server` and closes it or cancels its base context without a cause. In each, a failure with the cancellation answers 499 and logs a warning. A failure after the response is written is only logged. The fixed middleware chain `recovery → tracing → access_log → metrics` cannot be turned off or reordered; optional middlewares run after it, in the order `middleware.enabled` lists them: the built-in `cors`, `timeout` (`100008 request timed out`, 504) and `ratelimit` (`100009 too many requests`, 429) take their parameters from `middleware.cors.*`, `middleware.timeout.*` and `middleware.ratelimit.*`, a program adds its own with `Registry.Register` (the sample's `served_by`) and calls `Registry.Validate` from its options object's `Validate`, so a name that is not registered fails start-up validation of every subcommand, naming it. `timeout` only sets the deadline of the request context: a handler that stops on it and returns without answering, or fails with the deadline error, gets the 504; a response written after the deadline, or a streaming response already started, is not rewritten. `ratelimit` is one in-process token bucket per server (one per process for the sample), shared by every client and route; each replica counts on its own. The requests are recorded into the process's `obs.Metrics` and traced with its `obs.Tracer`. Each request's trace ID continues an incoming W3C `traceparent` or is generated, and appears in the response body, the `X-Trace-Id` header and every log record of the request; there is no separate request ID. The `http.*` options block sets the address, timeouts and optional in-server TLS (`http.tls.cert_file` and `http.tls.key_file`; by default the gateway terminates TLS).

## Management port

`obs.Admin` is a component that serves, on `admin.addr` (default `:8081`; keep it off the gateway):

- `/livez`: 200 for as long as the process runs.
- `/readyz`: 200 when every check registered with `AddReadinessCheck` passes within `admin.readiness_timeout` (default `1s`); otherwise 503, with one `name: failed` or `name: timed out` line per failing check. The reasons go only to the log (`readiness check failed`).
- `/metrics`: Prometheus text format. It has the Go runtime and process metrics, plus `http_server_requests_total` and the `http_server_request_duration_seconds` histogram, both labelled by `method`, `route` template and `status`.
- `/version`: what the `version` command prints.
- `/debug/pprof`: the same paths as `net/http/pprof`, built on `runtime/pprof` so importing `obs` leaves `http.DefaultServeMux` alone. Named profiles take `?seconds=N` for the delta over that window. One difference: `go tool pprof` shows an `allocs` delta as `alloc_space` by default here, but as `inuse_space` against `net/http/pprof`, so pass `-sample_index` explicitly when comparing the two. Turn it off with `admin.pprof=false`. Lint forbids importing `net/http/pprof`.

None of these is served on the business port, where they answer with the `100006` envelope. Nothing pings itself after start-up.

**Release convention.** When the stop begins (SIGINT, SIGTERM or a failed component), `/readyz` answers 503 `shutting down` at once while `/livez` stays 200. The business port then keeps taking new requests for `shutdown.drain_window` (default `0s`), so load balancers can take the instance out of rotation, and only then do the components stop: requests in flight finish, the management server stops, the last spans are flushed. The drain window is part of `shutdown.timeout`, so it must be at least 0 and less than the timeout, and SIGTERM to exit never takes longer than the timeout. In a deployment, set the drain window to at least the time the load balancer needs to act on a failed readiness probe (probe period × failure threshold plus propagation), and the pod's termination grace period above `shutdown.timeout`. `serve` runs this as the `drain` component, last in its list so it stops first (`obs.Admin.Drain`).

`tracing.endpoint` takes an OTLP/HTTP traces URL, such as `http://otel-collector:4318/v1/traces`. When it is set, spans are exported in batches. The tracer (`obs.Tracer`) is itself a component: `serve` starts it first, so it stops last and flushes the remaining spans within the same `shutdown.timeout`. When `tracing.endpoint` is empty (the default), nothing is exported and trace IDs are generated all the same.

The Go toolchain is pinned by the `toolchain` line in `go.mod`. Lint tools are pinned in the `Makefile` and installed into `./bin` on first use, so local runs and CI use the same versions.

## Redis

`redisx.New` returns an initialized go-redis client (`*redis.Client`: spec #1 lets corekit's API expose only gin, gorm, pflag and go-redis types): the one connection pool a program's cache, locks and queues share. It takes the `redis.*` options block (`redis.addr`, `redis.password`, redacted when printed, `redis.db`, `redis.pool_size`, the base number of pooled connections, which go-redis exceeds when they are all busy) and the process's `obs.Tracer`. Every command made with a request's context is a client span (`redis GET`, `redis SET`, `redis PIPELINE`, ...) in that request's trace; calls outside any span, such as readiness checks, start no trace. Every call honours its context's deadline. Register `redisx.Ping` as the `redis` readiness check, so `/readyz` fails while Redis is unreachable and `/livez` stays up.

The sample uses Redis only when `redis.addr` is set (empty by default): its store is then wrapped in a read cache (`cachedUserStore`). `GET /users/:id` reads through it, keeping a user 5 minutes under `sample:user:<id>`, and falls back to the database, logging a warning, when Redis fails. `PUT` and `DELETE /users/:id` delete the entry once the database has changed, so every process sharing the database and Redis reads the new value next, a restarted one included. go-redis would print its own log lines (a pool failing to dial, for instance) as plain text on stderr; the sample's `main` hands them to the process log as `redis client` warnings with `redis.SetLogger`, a process-wide setting that `redisx` leaves to the program.

`testkit.StartRedis` starts a real Redis (`redis:7-alpine`) in a container for one test with testcontainers, and `Stop` stops it to test what happens once Redis is gone.

## CI

`.github/workflows/ci.yml` runs on every push and pull request: `make lint`, `make test` (on the runner's Docker daemon, which the MySQL and Redis containers use; it also fails when `docs/errcodes.md` differs from the sample's `errcodes` export), `make build`, and a check that every commit subject follows [Conventional Commits](https://www.conventionalcommits.org) (`scripts/check-commits.sh`).
