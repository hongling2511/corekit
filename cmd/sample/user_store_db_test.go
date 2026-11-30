package main

import (
	"context"
	"io/fs"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/hongling2511/corekit/db"
	"github.com/hongling2511/corekit/errx"
	"github.com/hongling2511/corekit/testkit"
)

// The database store is tested against a real MySQL in a container, each
// test on a fresh database brought to the latest version.
func TestUserDBStore(t *testing.T) {
	ctx := context.Background()
	mysql, err := testkit.StartMySQL(ctx)
	require.NoError(t, err)
	t.Cleanup(func() { _ = mysql.Terminate(ctx) })

	newStore := func(t *testing.T) *userDBStore {
		t.Helper()
		opts := db.NewOptions()
		opts.DSN = mysql.NewDatabase(t.Context(), t)
		g, err := db.Open(ctx, opts, nil)
		require.NoError(t, err)
		t.Cleanup(func() { _ = db.Close(ctx, g) })
		migrations, err := fs.Sub(migrationFiles, "migrations")
		require.NoError(t, err)
		require.NoError(t, db.Migrate(ctx, g, migrations))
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

		for _, id := range []string{"42", "0", "-1", "abc", "99999999999999999999", "01", "+1"} {
			_, getErr := s.Get(ctx, id)
			updateErr := s.Update(ctx, User{ID: id, Name: "x"})
			deleteErr := s.Delete(ctx, id)
			for _, err := range []error{getErr, updateErr, deleteErr} {
				assert.Equal(t, ErrUserNotFound, errx.Translate(err), id)
			}
		}
	})
	t.Run("reports a database failure as the database error code", func(t *testing.T) {
		opts := db.NewOptions()
		opts.DSN = mysql.NewDatabase(t.Context(), t) // never migrated: there is no users table
		g, err := db.Open(ctx, opts, nil)
		require.NoError(t, err)
		t.Cleanup(func() { _ = db.Close(ctx, g) })
		s := newUserDBStore(g)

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
