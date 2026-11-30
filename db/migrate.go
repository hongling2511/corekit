package db

import (
	"context"
	"fmt"
	"io/fs"
	"log/slog"
	"time"

	"github.com/pressly/goose/v3"
	"gorm.io/gorm"
)

// Migrate applies, in version order, every migration in migrations not
// applied yet, bringing the database to the latest version. migrations
// holds goose SQL files (00001_create_users.sql, ...) at its root, written
// for the database g is open on (MySQL or PostgreSQL); embed them in the
// binary with embed.FS. The applied versions are recorded in
// the goose_db_version table. Each applied migration is logged.
func Migrate(ctx context.Context, g *gorm.DB, migrations fs.FS) error {
	sqlDB, err := g.DB()
	if err != nil {
		return err
	}
	d, err := lookupDriver(g.Name())
	if err != nil {
		return fmt.Errorf("migrate: %w", err)
	}
	p, err := goose.NewProvider(d.goose, sqlDB, migrations, goose.WithDisableGlobalRegistry(true))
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
