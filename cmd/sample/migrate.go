package main

import (
	"context"
	"io/fs"

	"github.com/hongling2511/corekit/app"
	"github.com/hongling2511/corekit/db"
)

// migrateCommand brings the database to the latest version with the
// migrations embedded in the binary. It runs the same start-up pipeline
// as every other subcommand.
func migrateCommand(opts *Options) app.Command {
	return app.Command{
		Name:  "migrate",
		Short: "Bring the database to the latest version with the embedded migrations",
		Run: func(ctx context.Context) error {
			migrations, err := fs.Sub(migrationFiles, "migrations")
			if err != nil {
				return err
			}
			g, err := db.Open(ctx, &opts.DB, nil)
			if err != nil {
				return err
			}
			err = db.Migrate(ctx, g, migrations)
			if cerr := db.Close(context.WithoutCancel(ctx), g); err == nil {
				err = cerr
			}
			return err
		},
	}
}
