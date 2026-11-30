package main

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/hongling2511/corekit/db"
	"github.com/hongling2511/corekit/errx"
	"github.com/hongling2511/corekit/testkit"
)

// The database store is tested against each database the sample supports,
// a real server in a container, each test on a fresh database brought to
// the latest version.
func TestSecretDBStore(t *testing.T) {
	for _, d := range []struct {
		driver string
		start  func(context.Context) (dbServer, error)
		// otherFK adds a second foreign key on secrets.user_id, to a table
		// others that holds no row.
		otherFK []string
	}{
		{"mysql", func(ctx context.Context) (dbServer, error) { return testkit.StartMySQL(ctx) }, []string{
			"CREATE TABLE others (id BIGINT UNSIGNED NOT NULL, PRIMARY KEY (id))",
			"ALTER TABLE secrets ADD CONSTRAINT fk_secrets_other FOREIGN KEY (user_id) REFERENCES others (id)",
		}},
		{"postgres", func(ctx context.Context) (dbServer, error) { return testkit.StartPostgres(ctx) }, []string{
			"CREATE TABLE others (id NUMERIC(20) NOT NULL, PRIMARY KEY (id))",
			"ALTER TABLE secrets ADD CONSTRAINT fk_secrets_other FOREIGN KEY (user_id) REFERENCES others (id)",
		}},
	} {
		t.Run(d.driver, func(t *testing.T) {
			ctx := context.Background()
			srv, err := d.start(ctx)
			require.NoError(t, err)
			t.Cleanup(func() { _ = srv.Terminate(ctx) })
			newStores := func(t *testing.T) (*db.TxManager, *userDBStore, *secretDBStore) {
				t.Helper()
				opts := db.NewOptions()
				opts.Driver = d.driver
				opts.DSN = srv.NewDatabase(t.Context(), t)
				g, err := db.Open(ctx, opts, nil)
				require.NoError(t, err)
				t.Cleanup(func() { _ = db.Close(ctx, g) })
				files, err := migrations(d.driver)
				require.NoError(t, err)
				require.NoError(t, db.Migrate(ctx, g, files))
				tx := db.NewTxManager(g)
				return tx, newUserDBStore(tx), newSecretDBStore(tx)
			}

			t.Run("reports a user deleted since the check as not found", func(t *testing.T) {
				_, users, secrets := newStores(t)
				ada, err := users.Create(ctx, "ada")
				require.NoError(t, err)
				// Deleted after the service checked it exists, before the
				// insert: the foreign key to the user refuses it.
				require.NoError(t, users.Delete(ctx, ada.ID))

				_, err = secrets.Create(ctx, ada.ID, "ci")

				assert.Equal(t, ErrUserNotFound, errx.Translate(err))
				all, err := secrets.List(ctx)
				require.NoError(t, err)
				assert.Empty(t, all)
			})
			t.Run("reports another foreign key's refusal as the database error code", func(t *testing.T) {
				tx, users, secrets := newStores(t)
				for _, stmt := range d.otherFK {
					require.NoError(t, tx.Conn(ctx).Exec(stmt).Error)
				}
				ada, err := users.Create(ctx, "ada")
				require.NoError(t, err)

				_, err = secrets.Create(ctx, ada.ID, "ci")

				assert.Equal(t, errx.ErrDatabase, errx.Translate(err), "the user exists: not a missing user")
				assert.Contains(t, err.Error(), "fk_secrets_other", "the cause stays in the error, for the log")
			})
		})
	}
}
