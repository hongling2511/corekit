package db

import (
	"context"
	"log/slog"
	"time"
)

// observer logs and traces the statements of a pool, writing to the default
// slog logger with the statement's context, so each record carries that
// context's trace_id.
//
// Every statement is logged as "sql" at debug level; one taking longer than
// the slow threshold as "slow sql" at warn level, with slow=true; a failed
// one as "sql failed" at error level. Statements are logged with
// placeholders, never with their values.
type observer struct {
	slow   time.Duration
	tracer Tracer // nil: no spans
	system string // the db.system.name of the spans
}

// unknownRows is the row count of a statement that gives none.
const unknownRows int64 = -1

// log logs query, begun at begin, that affected rows and ended with err.
func (o *observer) log(ctx context.Context, begin time.Time, query string, rows int64, err error) {
	elapsed := time.Since(begin)
	failed := err != nil
	slow := elapsed > o.slow
	level := slog.LevelDebug
	switch {
	case failed:
		level = slog.LevelError
	case slow:
		level = slog.LevelWarn
	}
	if !slog.Default().Enabled(ctx, level) {
		return
	}
	attrs := []slog.Attr{slog.String("sql", query)}
	if rows != unknownRows {
		attrs = append(attrs, slog.Int64("rows", rows))
	}
	attrs = append(attrs, slog.Float64("elapsed_ms", float64(elapsed)/float64(time.Millisecond)))
	msg := "sql"
	if slow {
		msg = "slow sql"
		attrs = append(attrs, slog.Bool("slow", true), slog.String("slow_threshold", o.slow.String()))
	}
	if failed {
		msg = "sql failed"
		attrs = append(attrs, slog.String("error", err.Error()))
	}
	slog.LogAttrs(ctx, level, msg, attrs...)
}
