package db_test

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/hongling2511/corekit/db"
)

type span struct {
	name  string
	err   error
	attrs map[string]string
}

type spanKey struct{}

// recorder is a db.Tracer that keeps the spans it ends.
type recorder struct{ spans []span }

func (r *recorder) StartClientSpan(ctx context.Context, name string) (context.Context, func(error, map[string]string)) {
	return context.WithValue(ctx, spanKey{}, name), func(err error, attrs map[string]string) {
		r.spans = append(r.spans, span{name, err, attrs})
	}
}

// spanHandler adds the span a record's context carries, as log's handler adds its trace_id.
type spanHandler struct{ slog.Handler }

func (h spanHandler) Handle(ctx context.Context, r slog.Record) error {
	name, _ := ctx.Value(spanKey{}).(string)
	r.AddAttrs(slog.String("span", name))
	return h.Handler.Handle(ctx, r)
}

// testSQLIsObserved checks the logs and the spans of the statements run on
// TxManager.SQL; dsn names an empty database.
func testSQLIsObserved(t *testing.T, driver, dsn string) {
	ctx := context.Background()
	var out bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(spanHandler{slog.NewJSONHandler(&out, &slog.HandlerOptions{Level: slog.LevelDebug})}))
	defer slog.SetDefault(old)
	arg, system := "?", "mysql"
	if driver == "postgres" {
		arg, system = "$1", "postgresql"
	}
	open := func(t *testing.T, slow time.Duration) (db.DBTX, *recorder) {
		t.Helper()
		opts := db.NewOptions()
		opts.Driver, opts.DSN, opts.SlowThreshold = driver, dsn, slow
		tracer := &recorder{}
		g, err := db.Open(ctx, opts, tracer)
		require.NoError(t, err)
		t.Cleanup(func() { _ = db.Close(ctx, g) })
		return db.NewTxManager(g).SQL(ctx), tracer
	}
	c, tracer := open(t, time.Minute)
	// last returns the log record and the span of the one statement run since the last call.
	last := func(t *testing.T, tracer *recorder) (map[string]any, span) {
		t.Helper()
		lines := strings.Split(strings.TrimSpace(out.String()), "\n")
		out.Reset()
		require.Len(t, lines, 1)
		require.Len(t, tracer.spans, 1)
		var record map[string]any
		require.NoError(t, json.Unmarshal([]byte(lines[0]), &record))
		s := tracer.spans[0]
		tracer.spans = nil
		assert.Equal(t, s.name, record["span"], "logged in the span's context")
		assert.NotContains(t, lines[0], "hidden", "a value")
		assert.Equal(t, map[string]string{"db.system.name": system, "db.query.text": record["sql"].(string)}, s.attrs)
		return record, s
	}

	_, err := c.ExecContext(ctx, "CREATE TABLE notes (name VARCHAR(64) NOT NULL)")
	require.NoError(t, err)
	_, s := last(t, tracer)
	assert.Equal(t, "db.raw", s.name)

	for _, tt := range []struct {
		sql, span string
		rows      float64
	}{
		{"INSERT INTO notes (name) VALUES (" + arg + ")", "db.create", 1},
		{"-- name: Rename :execrows\nUPDATE notes SET name = " + arg, "db.update", 1},
		{"DELETE\nFROM notes WHERE name <> " + arg, "db.delete", 0},
	} {
		_, err := c.ExecContext(ctx, tt.sql, "hidden")
		require.NoError(t, err)
		record, s := last(t, tracer)
		assert.Equal(t, "sql", record["msg"])
		assert.Equal(t, "DEBUG", record["level"])
		assert.Equal(t, tt.sql, record["sql"])
		assert.Equal(t, tt.rows, record["rows"], tt.sql)
		assert.Equal(t, tt.span, s.name)
		assert.NoError(t, s.err)
	}

	rows, err := c.QueryContext(ctx, "-- name: List :many\nSELECT name FROM notes WHERE name = "+arg, "hidden")
	require.NoError(t, err)
	require.True(t, rows.Next())
	require.NoError(t, rows.Close())
	require.NoError(t, rows.Err())
	record, s := last(t, tracer)
	assert.Equal(t, "db.query", s.name)
	assert.NotContains(t, record, "rows", "not known for a query")

	var name string
	err = c.QueryRowContext(ctx, "SELECT name FROM notes WHERE name = "+arg, "hidden too").Scan(&name)
	require.ErrorIs(t, err, sql.ErrNoRows)
	record, s = last(t, tracer)
	assert.Equal(t, "sql", record["msg"], "finding no row is not a failure")
	assert.NoError(t, s.err)

	err = c.QueryRowContext(ctx, "SELECT name FROM missing WHERE name = "+arg, "hidden").Scan(&name)
	require.Error(t, err)
	record, s = last(t, tracer)
	assert.Equal(t, "sql failed", record["msg"])
	assert.Equal(t, "ERROR", record["level"])
	assert.Contains(t, record["error"], "missing")
	assert.Equal(t, err, s.err)

	c, tracer = open(t, time.Nanosecond)
	require.NoError(t, c.QueryRowContext(ctx, "SELECT name FROM notes").Scan(&name))
	record, _ = last(t, tracer)
	assert.Equal(t, "slow sql", record["msg"])
	assert.Equal(t, "WARN", record["level"])
	assert.Equal(t, true, record["slow"])
	assert.Equal(t, "1ns", record["slow_threshold"])
}
