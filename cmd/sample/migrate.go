package main

import (
	"context"

	"github.com/hongling2511/corekit/app"
	"github.com/hongling2511/corekit/db"
)

// migrateCommand brings the database to the latest version with the
// migrations embedded in the binary for its driver. It runs the same start-up pipeline
// as every other subcommand.
func migrateCommand(opts *Options) app.Command {
	return app.Command{
		Name:  "migrate",
		Short: "Bring the database to the latest version with the embedded migrations",
		Run: func(ctx context.Context) error {
			g, err := db.Open(ctx, &opts.DB, nil)
			if err != nil {
				return err
			}
			// The database opened names the migrations, not db.driver as
			// written: an empty one opens MySQL.
			files, err := migrations(db.NewTxManager(g).Driver())
			if err == nil {
				err = db.Migrate(ctx, g, files)
			}
			if cerr := db.Close(context.WithoutCancel(ctx), g); err == nil {
				err = cerr
			}
			return err
		},
	}
}
