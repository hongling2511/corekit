package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"time"

	"github.com/pressly/goose/v3"
)

// Migrate applies, in version order, every migration in migrations not
// applied yet, bringing the database to the latest version. migrations
// holds goose SQL files (00001_create_users.sql, ...) at its root, written
// for the database pool is open on (MySQL or PostgreSQL); embed them in the
// binary with embed.FS. The applied versions are recorded in
// the goose_db_version table. Each applied migration is logged.
func Migrate(ctx context.Context, pool *sql.DB, migrations fs.FS) error {
	name, _ := opened(pool)
	if name == "" {
		return errors.New("migrate: the pool is on neither MySQL nor PostgreSQL")
	}
	d, err := lookupDriver(name)
	if err != nil {
		return fmt.Errorf("migrate: %w", err)
	}
	p, err := goose.NewProvider(d.goose, pool, migrations, goose.WithDisableGlobalRegistry(true))
	if err != nil {
		return fmt.Errorf("migrate: %w", err)
	}
	results, err := p.Up(ctx)
	for _, r := range results {
		if r.Error == nil {
			slog.InfoContext(ctx, "migration applied", "version", r.Source.Version, "file", r.Source.Path,
				"elapsed_ms", float64(r.Duration)/float64(time.Millisecond))
		}
	}
	if err != nil {
		return fmt.Errorf("migrate: %w", err)
	}
	version, err := p.GetDBVersion(ctx)
	if err != nil {
		return fmt.Errorf("migrate: %w", err)
	}
	slog.InfoContext(ctx, "database migrated", "version", version, "applied", len(results))
	return nil
}
