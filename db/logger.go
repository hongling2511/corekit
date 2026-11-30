package db

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// sqlLogger is gorm's logger, writing to the default slog logger with the
// statement's context, so each record carries that context's trace_id.
//
// Every statement is logged as "sql" at debug level; one taking longer than
// the slow threshold as "slow sql" at warn level, with slow=true; a failed
// one as "sql failed" at error level. A record not found is not a failure.
// Statements are logged with placeholders, never with their values.
type sqlLogger struct {
	slow time.Duration
}

func (l *sqlLogger) LogMode(logger.LogLevel) logger.Interface { return l }

func (l *sqlLogger) Info(ctx context.Context, msg string, args ...any) {
	slog.InfoContext(ctx, fmt.Sprintf(msg, args...))
}

func (l *sqlLogger) Warn(ctx context.Context, msg string, args ...any) {
	slog.WarnContext(ctx, fmt.Sprintf(msg, args...))
}

func (l *sqlLogger) Error(ctx context.Context, msg string, args ...any) {
	slog.ErrorContext(ctx, fmt.Sprintf(msg, args...))
}

func (l *sqlLogger) Trace(ctx context.Context, begin time.Time, fc func() (string, int64), err error) {
	elapsed := time.Since(begin)
	failed := err != nil && !errors.Is(err, gorm.ErrRecordNotFound)
	slow := elapsed > l.slow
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
	sql, rows := fc()
	attrs := []slog.Attr{
		slog.String("sql", sql),
		slog.Int64("rows", rows),
		slog.Float64("elapsed_ms", float64(elapsed)/float64(time.Millisecond)),
	}
	msg := "sql"
	if slow {
		msg = "slow sql"
		attrs = append(attrs, slog.Bool("slow", true), slog.String("slow_threshold", l.slow.String()))
	}
	if failed {
		msg = "sql failed"
		attrs = append(attrs, slog.String("error", err.Error()))
	}
	slog.LogAttrs(ctx, level, msg, attrs...)
}

// ParamsFilter drops the values, so statements are logged with placeholders.
func (l *sqlLogger) ParamsFilter(_ context.Context, sql string, _ ...any) (string, []any) {
	return sql, nil
}
