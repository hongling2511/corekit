package main

import (
	"context"
	"math"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/hongling2511/corekit/db"
	"github.com/hongling2511/corekit/errx"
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
	for _, driver := range []string{"mysql", "postgres"} {
		t.Run(driver, func(t *testing.T) {
			testUserDBStore(t, driver, DBServers[driver].Get(t.Context(), t))
		})
	}
}

// Options built without NewOptions, as callers of the library did before
// it had a driver, still open MySQL.
func TestOptionsWithoutADriverOpenMySQL(t *testing.T) {
	ctx := context.Background()
	opts := db.Options{DSN: DBServers["mysql"].Get(ctx, t).NewDatabase(t.Context(), t), SlowThreshold: time.Second}

	require.NoError(t, opts.Validate())
	g, err := db.Open(ctx, &opts, nil)
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close(ctx, g) })
	files, err := migrations("mysql")
	require.NoError(t, err)
	require.NoError(t, db.Migrate(ctx, g, files))
	ada, err := newUserDBStore(db.NewTxManager(g)).Create(ctx, "ada")
	require.NoError(t, err)
	assert.Equal(t, "ada", ada.Name)

	opts.Driver = "sqlite"
	assert.EqualError(t, opts.Validate(), `db.driver: invalid value "sqlite", want mysql or postgres`, "a driver named is still checked")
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
		return newUserDBStore(db.NewTxManager(g))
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
		users, total, err := s.List(ctx, 20, 0)
		require.NoError(t, err)
		assert.Equal(t, []User{ada, bob}, users, "creation order")
		assert.Equal(t, 2, total)
	})
	t.Run("lists a page as the fake does", func(t *testing.T) {
		s, fake := newStore(t), newFakeUserStore()
		for _, name := range []string{"ada", "bob", "cyd", "dee", "eve"} {
			for _, store := range []userStore{s, fake} {
				_, err := store.Create(ctx, name)
				require.NoError(t, err)
			}
		}
		for _, p := range []struct {
			limit, offset int
			want          []string
		}{
			{2, 0, []string{"ada", "bob"}},
			{2, 2, []string{"cyd", "dee"}},
			{2, 4, []string{"eve"}},
			{2, 6, nil},
			{100, math.MaxInt, nil},
		} {
			for _, store := range []userStore{s, fake} {
				users, total, err := store.List(ctx, p.limit, p.offset)
				require.NoError(t, err)
				var names []string
				for _, u := range users {
					names = append(names, u.Name)
				}
				assert.Equal(t, p.want, names, "%T: limit %d, offset %d", store, p.limit, p.offset)
				assert.Equal(t, 5, total)
			}
		}
	})
	t.Run("refuses a name another user has as the fake does", func(t *testing.T) {
		for _, s := range []userStore{newStore(t), newFakeUserStore()} {
			long := strings.Repeat("é", 255)
			for _, name := range []string{"José", "Jose", long} { // an accent makes another name
				_, err := s.Create(ctx, name)
				require.NoError(t, err, "%T: %s", s, name)
			}
			bob, err := s.Create(ctx, "bob")
			require.NoError(t, err)

			for _, name := range []string{"José", "jOSÉ", "BOB", strings.ToUpper(long)} {
				_, err := s.Create(ctx, name)
				assert.Equal(t, ErrUserNameTaken, errx.Translate(err), "%T: %s", s, name)
			}
			assert.Equal(t, ErrUserNameTaken, errx.Translate(s.Update(ctx, User{ID: bob.ID, Name: "JOSE"})), "%T", s)
			assert.Equal(t, ErrUserNotFound, errx.Translate(s.Update(ctx, User{ID: "42", Name: "nobody"})), "%T", s)
			require.NoError(t, s.Update(ctx, User{ID: bob.ID, Name: "bob"}), "%T: their own name", s)
			require.NoError(t, s.Update(ctx, User{ID: bob.ID, Name: "Bob"}), "%T: their own name in another case", s)
			_, total, err := s.List(ctx, 20, 0)
			require.NoError(t, err)
			assert.Equal(t, 4, total)
		}
	})
	t.Run("reports another unique index's refusal as the database error code", func(t *testing.T) {
		s := newStore(t)
		require.NoError(t, s.tx.Conn(ctx).Exec("CREATE UNIQUE INDEX uq_other ON users (password_hash)").Error)
		_, err := s.Create(ctx, "ada")
		require.NoError(t, err)

		_, err = s.Create(ctx, "bob") // both without a password

		assert.Equal(t, errx.ErrDatabase, errx.Translate(err))
	})
	t.Run("lists none as empty", func(t *testing.T) {
		users, total, err := newStore(t).List(ctx, 20, 0)

		require.NoError(t, err)
		assert.Empty(t, users)
		assert.Zero(t, total)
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
	t.Run("reads, updates and deletes a user whose ID is past the signed 64-bit range", func(t *testing.T) {
		// Both schemas hold every unsigned 64-bit key, as MySQL's BIGINT UNSIGNED does.
		s := newStore(t)
		const big = "9223372036854775808" // 2^63
		key, _ := strconv.ParseUint(big, 10, 64)
		require.NoError(t, s.tx.Conn(ctx).Exec("INSERT INTO users (id, name) VALUES (?, ?)", key, "existing").Error)

		users, total, err := s.List(ctx, 20, 0)
		require.NoError(t, err)
		assert.Equal(t, []User{{ID: big, Name: "existing"}}, users)
		assert.Equal(t, 1, total)
		got, err := s.Get(ctx, big)
		require.NoError(t, err)
		assert.Equal(t, User{ID: big, Name: "existing"}, got)
		require.NoError(t, s.Update(ctx, User{ID: big, Name: "renamed"}))
		got, err = s.Get(ctx, big)
		require.NoError(t, err)
		assert.Equal(t, "renamed", got.Name)
		require.NoError(t, s.Delete(ctx, big))
		_, err = s.Get(ctx, big)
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
		s := newUserDBStore(db.NewTxManager(open(t))) // never migrated: there is no users table

		_, _, listErr := s.List(ctx, 20, 0)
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
