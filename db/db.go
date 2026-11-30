// Package db opens corekit's database connection pool: gorm over MySQL,
// configured by an embeddable options block, logging its SQL through
// log/slog (with the trace_id of the context and a slow-query mark),
// tracing every call as a child span of the caller's, with a readiness
// check (Ping) and migrations embedded in the binary (Migrate).
//
// The Store interfaces that use the pool belong to the business project,
// not to this package.
package db

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/go-sql-driver/mysql"
	"github.com/spf13/pflag"
	gormmysql "gorm.io/driver/mysql"
	"gorm.io/gorm"
)

// Options is the database options block. Embed it in an options object
// under the key "db"; its flags are --db.dsn, --db.max_open_conns,
// --db.max_idle_conns, --db.conn_max_lifetime, --db.conn_max_idle_time and
// --db.slow_threshold.
type Options struct {
	// DSN is the MySQL data source name, such as
	// user:password@tcp(127.0.0.1:3306)/app; it is a secret, redacted when printed.
	DSN             string        `mapstructure:"dsn" secret:"true"`
	MaxOpenConns    int           `mapstructure:"max_open_conns"`     // open connections at most; 0 is unlimited
	MaxIdleConns    int           `mapstructure:"max_idle_conns"`     // idle connections kept at most
	ConnMaxLifetime time.Duration `mapstructure:"conn_max_lifetime"`  // a connection is closed after this long; 0 never
	ConnMaxIdleTime time.Duration `mapstructure:"conn_max_idle_time"` // an idle connection is closed after this long; 0 never
	SlowThreshold   time.Duration `mapstructure:"slow_threshold"`     // a statement taking longer is logged as a slow query
}

// NewOptions returns the default database options: no DSN, 100 open and 10
// idle connections, connections recycled after an hour or 10 idle minutes,
// a 200ms slow-query threshold.
func NewOptions() *Options {
	return &Options{
		MaxOpenConns:    100,
		MaxIdleConns:    10,
		ConnMaxLifetime: time.Hour,
		ConnMaxIdleTime: 10 * time.Minute,
		SlowThreshold:   200 * time.Millisecond,
	}
}

// AddFlags declares the block's flags on fs.
func (o *Options) AddFlags(fs *pflag.FlagSet) {
	fs.StringVar(&o.DSN, "db.dsn", o.DSN, "MySQL data source name, such as user:password@tcp(127.0.0.1:3306)/app")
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
	if o.DSN != "" {
		if _, err := parseDSN(o.DSN); err != nil {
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

// Open returns a connection pool configured by opts, logging through the
// default slog logger and tracing with tracer (none when nil). It does not contact the
// server: a server that is down shows in Ping, and so in readiness, not as
// a start-up failure. Close it when done.
func Open(ctx context.Context, opts *Options, tracer Tracer) (*gorm.DB, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if opts.DSN == "" {
		return nil, errors.New("db.dsn: must not be empty")
	}
	cfg, err := parseDSN(opts.DSN)
	if err != nil {
		return nil, err
	}
	cfg.ParseTime = true // scan DATETIME into time.Time, as gorm and the migrations expect
	// Skipping the version query keeps Open off the network; the dialect
	// then assumes MySQL 8 or later.
	g, err := gorm.Open(gormmysql.New(gormmysql.Config{DSN: cfg.FormatDSN(), SkipInitializeWithVersion: true}), &gorm.Config{
		Logger:               &sqlLogger{slow: opts.SlowThreshold},
		DisableAutomaticPing: true,
	})
	if err != nil {
		return nil, fmt.Errorf("open database: %w", err)
	}
	sqlDB, err := g.DB()
	if err != nil {
		return nil, fmt.Errorf("open database: %w", err)
	}
	if tracer != nil {
		if err := registerTracing(g, tracer); err != nil {
			_ = sqlDB.Close()
			return nil, err
		}
	}
	sqlDB.SetMaxOpenConns(opts.MaxOpenConns)
	sqlDB.SetMaxIdleConns(opts.MaxIdleConns)
	sqlDB.SetConnMaxLifetime(opts.ConnMaxLifetime)
	sqlDB.SetConnMaxIdleTime(opts.ConnMaxIdleTime)
	return g, nil
}

// parseDSN parses a MySQL DSN. The DSN holds the password: the error names
// the key, never the value.
func parseDSN(dsn string) (*mysql.Config, error) {
	cfg, err := mysql.ParseDSN(dsn)
	if err != nil {
		return nil, errors.New("db.dsn: invalid MySQL data source name")
	}
	return cfg, nil
}

// Ping reports whether the server answers, giving up when ctx is done. It
// is the readiness check of the database.
func Ping(ctx context.Context, g *gorm.DB) error {
	sqlDB, err := g.DB()
	if err != nil {
		return err
	}
	return sqlDB.PingContext(ctx)
}

// Close closes the pool, waiting for the statements in flight to finish.
// When ctx is done first it returns ctx's error at once; the pool still
// closes once those statements end.
func Close(ctx context.Context, g *gorm.DB) error {
	sqlDB, err := g.DB()
	if err != nil {
		return err
	}
	done := make(chan error, 1)
	go func() { done <- sqlDB.Close() }()
	select {
	case err = <-done:
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}
