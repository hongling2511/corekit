package db

import (
	"context"
	"database/sql"
	"strings"
	"time"

	"gorm.io/gorm"
)

// DBTX runs SQL as written, on the pool or in a transaction: the interface
// the code sqlc generates (for database/sql) takes. TxManager.SQL returns one.
type DBTX interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
	PrepareContext(ctx context.Context, query string) (*sql.Stmt, error)
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

// SQL returns the connection a store runs its SQL on: the transaction of
// this manager ctx carries, or else the pool, as Conn does for gorm. Both
// give the same transaction, so a store may use either.
//
// Each statement is logged and traced as gorm's are, in the context of the
// call: a client span named db.query, db.create, db.update or db.delete
// after what it does (db.raw for anything else), and a log record with
// placeholders, never values. A record has "rows", the rows affected, for
// ExecContext alone. For the queries both cover the time to the first row:
// an error reading later rows reaches only the caller. What a statement
// from PrepareContext runs is neither logged nor traced.
//
// Placeholders are the database's own: ? for MySQL, $1 for PostgreSQL.
func (m *TxManager) SQL(ctx context.Context) DBTX {
	g := m.Conn(ctx)
	obs, ok := g.Logger.(*sqlLogger)
	if !ok { // a pool Open did not make
		obs = &sqlLogger{slow: NewOptions().SlowThreshold, system: g.Name()}
	}
	return observedDBTX{DBTX: g.Statement.ConnPool, obs: obs}
}

// Driver returns the database's name as Options.Driver has it: "mysql" or
// "postgres". A store whose SQL differs between the two chooses by it.
func (m *TxManager) Driver() string { return m.db.Name() }

var _ DBTX = gorm.ConnPool(nil)

// observedDBTX is a DBTX that logs and traces its statements.
type observedDBTX struct {
	DBTX
	obs *sqlLogger
}

func (d observedDBTX) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	ctx, done := d.obs.start(ctx, query, "db.raw")
	res, err := d.DBTX.ExecContext(ctx, query, args...)
	rows := unknownRows
	if err == nil {
		if n, rowsErr := res.RowsAffected(); rowsErr == nil {
			rows = n
		}
	}
	done(rows, err)
	return res, err
}

func (d observedDBTX) QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error) {
	ctx, done := d.obs.start(ctx, query, "db.query")
	rows, err := d.DBTX.QueryContext(ctx, query, args...)
	done(unknownRows, err)
	return rows, err
}

func (d observedDBTX) QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row {
	ctx, done := d.obs.start(ctx, query, "db.query")
	row := d.DBTX.QueryRowContext(ctx, query, args...)
	done(unknownRows, row.Err()) // no row is not an error here: Scan reports it
	return row
}

// start begins the span of one statement, named fallback unless the
// statement's verb names it. The function it returns ends the span and
// logs the statement.
func (l *sqlLogger) start(ctx context.Context, query, fallback string) (context.Context, func(rows int64, err error)) {
	begin := time.Now()
	end := func(error, map[string]string) {}
	if l.tracer != nil {
		ctx, end = l.tracer.StartClientSpan(ctx, spanName(query, fallback))
	}
	return ctx, func(rows int64, err error) {
		l.log(ctx, begin, func() (string, int64) { return query, rows }, err)
		end(err, map[string]string{
			"db.system.name": l.system,
			"db.query.text":  query, // placeholders, never values
		})
	}
}

// spanName names the span of query after its first word, past the comment
// lines before it: sqlc starts every query with "-- name: ...".
func spanName(query, fallback string) string {
	query = strings.TrimSpace(query)
	for strings.HasPrefix(query, "--") {
		_, rest, _ := strings.Cut(query, "\n")
		query = strings.TrimSpace(rest)
	}
	verb, _, _ := strings.Cut(strings.ReplaceAll(query, "\n", " "), " ")
	switch strings.ToUpper(verb) {
	case "SELECT":
		return "db.query"
	case "INSERT":
		return "db.create"
	case "UPDATE":
		return "db.update"
	case "DELETE":
		return "db.delete"
	default:
		return fallback
	}
}
