// Package db opens corekit's database connection pool, a *sql.DB over MySQL or
// PostgreSQL, chosen by an embeddable options block, logging its SQL through
// log/slog (with the trace_id of the context and a slow-query mark),
// tracing every call as a child span of the caller's, with a readiness
// check (Ping), migrations embedded in the binary (Migrate) and a
// transaction manager that carries a transaction in the context
// (TxManager).
//
// The Store interfaces that use the pool belong to the business project,
// not to this package.
package db

import (
	"context"
	"database/sql"
	sqldriver "database/sql/driver"
	"errors"
	"fmt"
	"time"

	"github.com/go-sql-driver/mysql"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"
	"github.com/spf13/pflag"
)

// Options is the database options block. Embed it in an options object
// under the key "db"; its flags are --db.driver, --db.dsn, --db.max_open_conns,
// --db.max_idle_conns, --db.conn_max_lifetime, --db.conn_max_idle_time and
// --db.slow_threshold.
type Options struct {
	// Driver is the database: "mysql" (the default; empty means it too) or "postgres".
	Driver string `mapstructure:"driver"`
	// DSN is the data source name in the driver's own form: for MySQL
	// user:password@tcp(127.0.0.1:3306)/app, for PostgreSQL
	// postgres://user:password@127.0.0.1:5432/app; it is a secret, redacted when printed.
	DSN             string        `mapstructure:"dsn" secret:"true"`
	MaxOpenConns    int           `mapstructure:"max_open_conns"`     // open connections at most; 0 is unlimited
	MaxIdleConns    int           `mapstructure:"max_idle_conns"`     // idle connections kept at most
	ConnMaxLifetime time.Duration `mapstructure:"conn_max_lifetime"`  // a connection is closed after this long; 0 never
	ConnMaxIdleTime time.Duration `mapstructure:"conn_max_idle_time"` // an idle connection is closed after this long; 0 never
	SlowThreshold   time.Duration `mapstructure:"slow_threshold"`     // a statement taking longer is logged as a slow query
}

// The drivers Options.Driver names.
const (
	driverMySQL    = "mysql"
	driverPostgres = "postgres"
)

// NewOptions returns the default database options: MySQL, no DSN, 100 open and 10
// idle connections, connections recycled after an hour or 10 idle minutes,
// a 200ms slow-query threshold.
func NewOptions() *Options {
	return &Options{
		Driver:          driverMySQL,
		MaxOpenConns:    100,
		MaxIdleConns:    10,
		ConnMaxLifetime: time.Hour,
		ConnMaxIdleTime: 10 * time.Minute,
		SlowThreshold:   200 * time.Millisecond,
	}
}

// AddFlags declares the block's flags on fs.
func (o *Options) AddFlags(fs *pflag.FlagSet) {
	fs.StringVar(&o.Driver, "db.driver", o.Driver, "database driver: mysql or postgres")
	fs.StringVar(&o.DSN, "db.dsn", o.DSN, "data source name of the driver, such as user:password@tcp(127.0.0.1:3306)/app for mysql or postgres://user:password@127.0.0.1:5432/app for postgres")
	fs.IntVar(&o.MaxOpenConns, "db.max_open_conns", o.MaxOpenConns, "maximum open connections; 0 is unlimited")
	fs.IntVar(&o.MaxIdleConns, "db.max_idle_conns", o.MaxIdleConns, "maximum idle connections")
	fs.DurationVar(&o.ConnMaxLifetime, "db.conn_max_lifetime", o.ConnMaxLifetime, "close a connection after this long, such as 1h; 0 never")
	fs.DurationVar(&o.ConnMaxIdleTime, "db.conn_max_idle_time", o.ConnMaxIdleTime, "close an idle connection after this long, such as 10m; 0 never")
	fs.DurationVar(&o.SlowThreshold, "db.slow_threshold", o.SlowThreshold, "log statements taking longer than this as slow queries, such as 200ms")
}

// Complete does nothing; the block has no derived fields.
func (o *Options) Complete() error { return nil }

// Validate reports every invalid value, naming its key. An empty DSN is
// valid here, so subcommands that do not use the database run without one;
// Open rejects it.
func (o *Options) Validate() error {
	var errs []error
	if d, err := lookupDriver(o.Driver); err != nil {
		errs = append(errs, err)
	} else if o.DSN != "" {
		if _, err := d.connector(o.DSN); err != nil {
			errs = append(errs, err)
		}
	}
	for _, n := range []struct {
		key string
		v   int
	}{{"db.max_open_conns", o.MaxOpenConns}, {"db.max_idle_conns", o.MaxIdleConns}} {
		if n.v < 0 {
			errs = append(errs, fmt.Errorf("%s: invalid value %d, want 0 or more", n.key, n.v))
		}
	}
	for _, d := range []struct {
		key string
		v   time.Duration
	}{{"db.conn_max_lifetime", o.ConnMaxLifetime}, {"db.conn_max_idle_time", o.ConnMaxIdleTime}} {
		if d.v < 0 {
			errs = append(errs, fmt.Errorf("%s: invalid value %s, want 0 or a positive duration", d.key, d.v))
		}
	}
	if o.SlowThreshold <= 0 {
		errs = append(errs, fmt.Errorf("db.slow_threshold: invalid value %s, want a positive duration", o.SlowThreshold))
	}
	return errors.Join(errs...)
}

// Tracer starts the client span of one database call.
type Tracer interface {
	// StartClientSpan starts a client span named name, a child of the span
	// ctx carries. It returns ctx carrying the new span and the function
	// that ends it, recording err (nil on success) and attrs.
	StartClientSpan(ctx context.Context, name string) (context.Context, func(err error, attrs map[string]string))
}

// Open returns a connection pool configured by opts. It does not contact
// the server: a server that is down shows in Ping, and so in readiness, not
// as a start-up failure. Close it when done.
//
// A TxManager over the pool logs its statements through the default slog
// logger and traces them with tracer (none when nil); those run on the pool
// itself are neither logged nor traced.
func Open(ctx context.Context, opts *Options, tracer Tracer) (*sql.DB, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if opts.DSN == "" {
		return nil, errors.New("db.dsn: must not be empty")
	}
	d, err := lookupDriver(opts.Driver)
	if err != nil {
		return nil, err
	}
	c, err := d.connector(opts.DSN)
	if err != nil {
		return nil, err
	}
	pool := sql.OpenDB(openedConnector{c, openedDriver{
		Driver: c.Driver(),
		name:   d.name,
		obs:    &observer{slow: opts.SlowThreshold, tracer: tracer, system: d.system},
	}})
	pool.SetMaxOpenConns(opts.MaxOpenConns)
	pool.SetMaxIdleConns(opts.MaxIdleConns)
	pool.SetConnMaxLifetime(opts.ConnMaxLifetime)
	pool.SetConnMaxIdleTime(opts.ConnMaxIdleTime)
	return pool, nil
}

// openedDriver is the driver of a pool Open returned. The pool is all that
// NewTxManager and Migrate are given, so what they need to know of it
// travels here: they read it back with sql.DB's Driver.
type openedDriver struct {
	sqldriver.Driver
	name string // the Options.Driver value, never empty
	obs  *observer
}

// openedConnector makes the connections of its Connector, and names
// openedDriver as their driver.
type openedConnector struct {
	sqldriver.Connector
	driver openedDriver
}

func (c openedConnector) Driver() sqldriver.Driver { return c.driver }

// opened returns what Open knew of pool. For a pool made otherwise, with
// sql.Open say, it goes by the type of the pool's driver, with the default
// slow-query threshold and no tracer; name is "" for any other driver than
// the two Open uses.
func opened(pool *sql.DB) (name string, obs *observer) {
	switch d := pool.Driver().(type) {
	case openedDriver:
		return d.name, d.obs
	case *mysql.MySQLDriver:
		name = driverMySQL
	case *stdlib.Driver:
		name = driverPostgres
	default:
		return "", &observer{slow: NewOptions().SlowThreshold, system: "other_sql"}
	}
	d, _ := lookupDriver(name)
	return name, &observer{slow: NewOptions().SlowThreshold, system: d.system}
}

// driver is what Open, Validate and Migrate need of one database.
type driver struct {
	name string // the Options.Driver value
	// connector parses dsn into what makes the connections; it does not
	// contact the server. The DSN holds the password: its error names the
	// key, never the value.
	connector func(dsn string) (sqldriver.Connector, error)
	system    string        // the OpenTelemetry db.system.name
	goose     goose.Dialect // the dialect of the migrations
}

// lookupDriver returns the driver named name, an Options.Driver value.
func lookupDriver(name string) (driver, error) {
	switch name {
	case driverMySQL, "": // Options built before the field existed open MySQL
		return driver{name: driverMySQL, connector: mysqlConnector, system: "mysql", goose: goose.DialectMySQL}, nil
	case driverPostgres:
		return driver{name: driverPostgres, connector: postgresConnector, system: "postgresql", goose: goose.DialectPostgres}, nil
	default:
		return driver{}, fmt.Errorf("db.driver: invalid value %q, want mysql or postgres", name)
	}
}

func mysqlConnector(dsn string) (sqldriver.Connector, error) {
	cfg, err := mysql.ParseDSN(dsn)
	if err != nil {
		return nil, errors.New("db.dsn: invalid MySQL data source name")
	}
	cfg.ParseTime = true // scan DATETIME into time.Time, as sqlc and the migrations expect
	// An UPDATE affects the rows it matches, changed or not, as in
	// PostgreSQL: 0 then means there is no such row.
	cfg.ClientFoundRows = true
	c, err := mysql.NewConnector(cfg)
	if err != nil {
		return nil, errors.New("db.dsn: invalid MySQL data source name")
	}
	return c, nil
}

// postgresConnector takes a URL or key=value pairs. Like libpq, pgx fills
// in what the DSN leaves out from the PG* environment variables.
func postgresConnector(dsn string) (sqldriver.Connector, error) {
	cfg, err := pgx.ParseConfig(dsn)
	if err != nil {
		return nil, errors.New("db.dsn: invalid PostgreSQL data source name")
	}
	return stdlib.GetConnector(*cfg), nil
}

// Ping reports whether the server answers, giving up when ctx is done. It
// is the readiness check of the database.
func Ping(ctx context.Context, pool *sql.DB) error { return pool.PingContext(ctx) }

// Close closes the pool, waiting for the statements in flight to finish.
// When ctx is done first it returns ctx's error at once; the pool still
// closes once those statements end.
func Close(ctx context.Context, pool *sql.DB) error {
	done := make(chan error, 1)
	go func() { done <- pool.Close() }()
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}
