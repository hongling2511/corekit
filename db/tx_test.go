package db_test

import (
	"context"
	"database/sql"
	"errors"
	"testing"
	"time"

	_ "github.com/go-sql-driver/mysql" // drivers of the observer's connection
	_ "github.com/jackc/pgx/v5/stdlib"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/hongling2511/corekit/db"
	"github.com/hongling2511/corekit/errx"
	"github.com/hongling2511/corekit/testkit"
)

// server is a database server in a container: a testkit.MySQL or a testkit.Postgres.
type server interface {
	NewDatabase(ctx context.Context, t testing.TB) string
	Terminate(ctx context.Context) error
}

// The transaction manager is tested against each database db opens, a
// real server in a container. Each test writes through the manager and
// reads back on a connection of its own, which sees only what was
// committed.
func TestTxManager(t *testing.T) {
	for _, d := range []struct {
		driver, sqlDriver string
		start             func(context.Context) (server, error)
		unreachable       string // a DSN where nothing listens
	}{
		{"mysql", "mysql", func(ctx context.Context) (server, error) { return testkit.StartMySQL(ctx) }, "root:pw@tcp(127.0.0.1:1)/app"},
		{"postgres", "pgx", func(ctx context.Context) (server, error) { return testkit.StartPostgres(ctx) }, "postgres://root:pw@127.0.0.1:1/app"},
	} {
		t.Run(d.driver, func(t *testing.T) {
			srv, err := d.start(context.Background())
			require.NoError(t, err, "start %s (needs Docker)", d.driver)
			t.Cleanup(func() { _ = srv.Terminate(context.Background()) })
			testTxManager(t, d.driver, d.sqlDriver, srv, d.unreachable)
			t.Run("logs and traces the statements run on SQL", func(t *testing.T) {
				testSQLIsObserved(t, d.driver, srv.NewDatabase(t.Context(), t))
			})
		})
	}
}

func testTxManager(t *testing.T, driver, sqlDriver string, srv server, unreachable string) {
	ctx := context.Background()

	// setup returns a manager over a fresh database with a table items(name)
	// and a function counting the committed rows of items. The pool holds a
	// single connection: a transaction left open would keep it, and the
	// next statement would wait for it in vain.
	setup := func(t *testing.T) (*db.TxManager, func() int) {
		t.Helper()
		opts := db.NewOptions()
		opts.Driver = driver
		opts.DSN = srv.NewDatabase(t.Context(), t)
		opts.MaxOpenConns = 1
		g, err := db.Open(ctx, opts, nil)
		require.NoError(t, err)
		t.Cleanup(func() { _ = db.Close(ctx, g) })
		observer, err := sql.Open(sqlDriver, opts.DSN)
		require.NoError(t, err)
		t.Cleanup(func() { _ = observer.Close() })
		_, err = observer.ExecContext(ctx, "CREATE TABLE items (name VARCHAR(64) NOT NULL)")
		require.NoError(t, err)
		count := func() int {
			var n int
			require.NoError(t, observer.QueryRowContext(ctx, "SELECT COUNT(*) FROM items").Scan(&n))
			return n
		}
		return db.NewTxManager(g), count
	}
	insert := func(ctx context.Context, m *db.TxManager, name string) error {
		return m.Conn(ctx).Exec("INSERT INTO items (name) VALUES (?)", name).Error
	}
	// released asserts that the pool's connection is free again: the
	// transaction ended rather than being left open.
	released := func(t *testing.T, m *db.TxManager, count func() int) {
		t.Helper()
		before := count()
		ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		require.NoError(t, insert(ctx, m, "after"), "the connection went back to the pool")
		assert.Equal(t, before+1, count())
	}

	t.Run("commits when the function returns nil", func(t *testing.T) {
		m, count := setup(t)

		err := m.Transaction(ctx, func(ctx context.Context) error {
			if err := insert(ctx, m, "a"); err != nil {
				return err
			}
			assert.Equal(t, 0, count(), "not committed yet: the writes are in the transaction")
			return insert(ctx, m, "b")
		})

		require.NoError(t, err)
		assert.Equal(t, 2, count())
	})
	t.Run("rolls back when the function returns an error, which goes up unchanged", func(t *testing.T) {
		m, count := setup(t)
		failed := errors.New("second step failed")

		err := m.Transaction(ctx, func(ctx context.Context) error {
			if err := insert(ctx, m, "a"); err != nil {
				return err
			}
			return failed
		})

		assert.Same(t, failed, err)
		assert.Equal(t, 0, count())
		released(t, m, count)
	})
	t.Run("rolls back when the function panics, and the panic goes on", func(t *testing.T) {
		m, count := setup(t)

		assert.PanicsWithValue(t, "boom", func() {
			_ = m.Transaction(ctx, func(ctx context.Context) error {
				if err := insert(ctx, m, "a"); err != nil {
					return err
				}
				panic("boom")
			})
		})

		assert.Equal(t, 0, count())
		released(t, m, count)
	})
	t.Run("uses the pool outside a transaction", func(t *testing.T) {
		m, count := setup(t)

		require.NoError(t, insert(ctx, m, "a"))

		assert.Equal(t, 1, count(), "committed at once")
	})
	t.Run("a transaction cut by its context fails with the context's error, not a database error", func(t *testing.T) {
		m, count := setup(t)
		cancelled, cancel := context.WithCancel(ctx)
		cancel()

		beginErr := m.Transaction(cancelled, func(context.Context) error { return nil })

		ctx, cancel := context.WithCancel(ctx)
		commitErr := m.Transaction(ctx, func(ctx context.Context) error {
			if err := insert(ctx, m, "a"); err != nil {
				return err
			}
			cancel() // the request ends before the commit
			return nil
		})

		for _, err := range []error{beginErr, commitErr} {
			require.ErrorIs(t, err, context.Canceled)
			assert.NotEqual(t, errx.ErrDatabase, errx.Translate(err))
		}
		assert.Equal(t, 0, count())
		released(t, m, count)
	})
	t.Run("does not commit when the deadline has passed by the time the function returns nil", func(t *testing.T) {
		m, count := setup(t)
		for i := range 5 { // the window is short: try it again
			deadline, cancel := context.WithTimeout(ctx, 500*time.Millisecond)
			// A context's end reaches its children one by one: with many
			// siblings, the driver's child of deadline learns of it late.
			for range 10000 {
				_, stop := context.WithCancel(deadline)
				t.Cleanup(stop)
			}
			wrote := false
			err := m.Transaction(deadline, func(ctx context.Context) error {
				if err := insert(ctx, m, "a"); err != nil {
					return err
				}
				wrote = true // begun and written before the deadline
				<-ctx.Done() // the function sees the deadline pass, and returns nil all the same
				return nil
			})
			cancel()

			require.True(t, wrote, "round %d: the round reached the commit: %v", i, err)
			require.ErrorIs(t, err, context.DeadlineExceeded, "round %d: httpx.Fail answers it as 100008 request timed out", i)
			// Refused before the commit was tried, not by a commit that failed.
			require.EqualError(t, err, "commit transaction: context deadline exceeded", "round %d", i)
			assert.NotEqual(t, errx.ErrDatabase, errx.Translate(err))
			require.Equal(t, 0, count(), "round %d: nothing committed", i)
		}
		released(t, m, count)
	})
	t.Run("reports a failure to begin as the database error code", func(t *testing.T) {
		opts := db.NewOptions()
		opts.Driver = driver
		opts.DSN = unreachable
		g, err := db.Open(ctx, opts, nil)
		require.NoError(t, err)
		t.Cleanup(func() { _ = db.Close(ctx, g) })

		err = db.NewTxManager(g).Transaction(ctx, func(context.Context) error { return nil })

		assert.Equal(t, errx.ErrDatabase, errx.Translate(err))
	})
	t.Run("a transaction begun inside another joins it", func(t *testing.T) {
		m, count := setup(t)
		ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		failed := errors.New("outer step failed")

		err := m.Transaction(ctx, func(ctx context.Context) error {
			if err := m.Transaction(ctx, func(ctx context.Context) error { return insert(ctx, m, "inner") }); err != nil {
				return err
			}
			assert.Equal(t, 0, count(), "the inner one does not commit on its own")
			return failed
		})

		assert.Same(t, failed, err)
		assert.Equal(t, 0, count(), "the outer one rolls back both")
		released(t, m, count)
	})
	t.Run("SQL gives the transaction Conn gives, committed or rolled back with it", func(t *testing.T) {
		m, count := setup(t)
		both := func(ctx context.Context) error {
			if err := insert(ctx, m, "gorm"); err != nil {
				return err
			}
			_, err := m.SQL(ctx).ExecContext(ctx, "INSERT INTO items (name) VALUES ('sql')")
			return err
		}
		failed := errors.New("third step failed")

		err := m.Transaction(ctx, func(ctx context.Context) error {
			if err := both(ctx); err != nil {
				return err
			}
			assert.Equal(t, 0, count(), "not committed yet")
			return failed
		})
		assert.Same(t, failed, err)
		assert.PanicsWithValue(t, "boom", func() {
			_ = m.Transaction(ctx, func(ctx context.Context) error {
				if err := both(ctx); err != nil {
					return err
				}
				panic("boom")
			})
		})
		assert.Equal(t, 0, count())

		require.NoError(t, m.Transaction(ctx, both))
		assert.Equal(t, 2, count())
		_, err = m.SQL(ctx).ExecContext(ctx, "INSERT INTO items (name) VALUES ('alone')")
		require.NoError(t, err)
		assert.Equal(t, 3, count(), "outside a transaction it is the pool, which commits at once")
		released(t, m, count)
	})
	t.Run("an update counts the rows it matches, changed or not", func(t *testing.T) {
		m, _ := setup(t)
		require.NoError(t, insert(ctx, m, "a"))

		for name, want := range map[string]int64{"a": 1, "missing": 0} {
			res, err := m.SQL(ctx).ExecContext(ctx, "UPDATE items SET name = 'a' WHERE name = '"+name+"'")
			require.NoError(t, err)
			n, err := res.RowsAffected()
			require.NoError(t, err)
			assert.Equal(t, want, n, name)
			assert.Equal(t, want, m.Conn(ctx).Exec("UPDATE items SET name = 'a' WHERE name = ?", name).RowsAffected, "gorm: %s", name)
		}
	})
	t.Run("names its driver", func(t *testing.T) {
		m, _ := setup(t)
		assert.Equal(t, driver, m.Driver())
	})
}
