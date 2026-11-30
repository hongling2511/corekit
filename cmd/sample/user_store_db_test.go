package main

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/hongling2511/corekit/db"
	"github.com/hongling2511/corekit/errx"
	"github.com/hongling2511/corekit/testkit"
)

// dbServer is a database server in a container: a testkit.MySQL or a testkit.Postgres.
type dbServer interface {
	NewDatabase(ctx context.Context, t testing.TB) string
	Terminate(ctx context.Context) error
}

// The database store is tested against each database the sample supports,
// a real server in a container, each test on a fresh database brought to
// the latest version: the same tests, whatever the driver.
func TestUserDBStore(t *testing.T) {
	for _, d := range []struct {
		driver string
		start  func(context.Context) (dbServer, error)
	}{
		{"mysql", func(ctx context.Context) (dbServer, error) { return testkit.StartMySQL(ctx) }},
		{"postgres", func(ctx context.Context) (dbServer, error) { return testkit.StartPostgres(ctx) }},
	} {
		t.Run(d.driver, func(t *testing.T) {
			ctx := context.Background()
			srv, err := d.start(ctx)
			require.NoError(t, err)
			t.Cleanup(func() { _ = srv.Terminate(ctx) })
			testUserDBStore(t, d.driver, srv)
		})
	}
}

func testUserDBStore(t *testing.T, driver string, srv dbServer) {
	ctx := context.Background()
	open := func(t *testing.T) *gorm.DB {
		t.Helper()
		opts := db.NewOptions()
		opts.Driver = driver
		opts.DSN = srv.NewDatabase(t.Context(), t)
		g, err := db.Open(ctx, opts, nil)
		require.NoError(t, err)
		t.Cleanup(func() { _ = db.Close(ctx, g) })
		return g
	}
	newStore := func(t *testing.T) *userDBStore {
		t.Helper()
		g := open(t)
		files, err := migrations(driver)
		require.NoError(t, err)
		require.NoError(t, db.Migrate(ctx, g, files))
		return newUserDBStore(g)
	}

	t.Run("creates, lists and gets users", func(t *testing.T) {
		s := newStore(t)

		ada, err := s.Create(ctx, "ada")
		require.NoError(t, err)
		bob, err := s.Create(ctx, "bob")
		require.NoError(t, err)

		assert.NotEqual(t, ada.ID, bob.ID)
		got, err := s.Get(ctx, ada.ID)
		require.NoError(t, err)
		assert.Equal(t, User{ID: ada.ID, Name: "ada"}, got)
		users, err := s.List(ctx)
		require.NoError(t, err)
		assert.Equal(t, []User{ada, bob}, users, "creation order")
	})
	t.Run("lists none as empty", func(t *testing.T) {
		users, err := newStore(t).List(ctx)

		require.NoError(t, err)
		assert.Empty(t, users)
	})
	t.Run("updates a user, unchanged or not", func(t *testing.T) {
		s := newStore(t)
		ada, err := s.Create(ctx, "ada")
		require.NoError(t, err)

		require.NoError(t, s.Update(ctx, User{ID: ada.ID, Name: "ada lovelace"}))
		require.NoError(t, s.Update(ctx, User{ID: ada.ID, Name: "ada lovelace"}), "an unchanged row is still found")

		got, err := s.Get(ctx, ada.ID)
		require.NoError(t, err)
		assert.Equal(t, "ada lovelace", got.Name)
	})
	t.Run("deletes a user", func(t *testing.T) {
		s := newStore(t)
		ada, err := s.Create(ctx, "ada")
		require.NoError(t, err)

		require.NoError(t, s.Delete(ctx, ada.ID))

		_, err = s.Get(ctx, ada.ID)
		assert.ErrorIs(t, err, ErrUserNotFound)
	})
	t.Run("reports a missing user as not found", func(t *testing.T) {
		s := newStore(t)

		for _, id := range []string{"42", "0", "-1", "abc", "99999999999999999999", "9223372036854775808", "01", "+1"} {
			_, getErr := s.Get(ctx, id)
			updateErr := s.Update(ctx, User{ID: id, Name: "x"})
			deleteErr := s.Delete(ctx, id)
			for _, err := range []error{getErr, updateErr, deleteErr} {
				assert.Equal(t, ErrUserNotFound, errx.Translate(err), id)
			}
		}
	})
	t.Run("reports a database failure as the database error code", func(t *testing.T) {
		s := newUserDBStore(open(t)) // never migrated: there is no users table

		_, listErr := s.List(ctx)
		_, getErr := s.Get(ctx, "1")
		_, createErr := s.Create(ctx, "ada")
		updateErr := s.Update(ctx, User{ID: "1", Name: "x"})
		deleteErr := s.Delete(ctx, "1")

		for _, err := range []error{listErr, getErr, createErr, updateErr, deleteErr} {
			require.Error(t, err)
			assert.Equal(t, errx.ErrDatabase, errx.Translate(err))
			assert.Contains(t, err.Error(), "users", "the cause stays in the error, for the log")
		}
	})
}
