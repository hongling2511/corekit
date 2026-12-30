package db

import (
	"context"
	"database/sql"
	"fmt"

	"github.com/hongling2511/corekit/errx"
)

// TxManager runs functions in database transactions and gives stores the
// connection to use. Transaction puts its transaction in the context it
// hands the function; SQL takes it from there, or the pool when there is
// none. A store that always gets its connection from SQL therefore runs
// in the caller's transaction, if any, with one version of each method:
// the transaction's boundary lies with the caller (the service layer),
// which store and handler know nothing of.
//
// Stores and the code that calls Transaction share one manager: a
// transaction is found only by the manager that began it.
type TxManager struct {
	pool   *sql.DB
	driver string
	obs    *observer
}

// NewTxManager returns a transaction manager over pool, which Open
// returned: how its statements are logged and traced was set there.
func NewTxManager(pool *sql.DB) *TxManager {
	driver, obs := opened(pool)
	return &TxManager{pool: pool, driver: driver, obs: obs}
}

// txKey is the context key of the transaction m began.
type txKey struct{ m *TxManager }

// Transaction runs fn in a transaction: fn's context carries it, for SQL
// to find. When fn returns nil the transaction is committed; when fn
// returns an error, or panics, it is rolled back, and the error goes up
// unchanged, or the panic goes on.
//
// The transaction is bound to ctx: once ctx is done it is rolled back, and
// a begin or commit that fails then returns ctx's error (so a request cut
// by its deadline answers as a timeout). When fn returns nil but ctx is
// done by then, the transaction is rolled back, not committed, and ctx's
// error is returned. A cancellation that comes after the COMMIT has been
// sent cannot be told apart: the commit may or may not have taken effect.
// Any other failure to begin or commit is errx.ErrDatabase wrapping the
// cause.
//
// fn's context is valid only while fn runs: work fn starts, concurrent
// work included, must be done before fn returns. Use ctx, not fn's
// context, for work outside the transaction, before or after it.
//
// Called with a ctx already in a transaction of m, fn runs in that one: it
// commits or rolls back with it, as the outermost call decides. There are
// no nested transactions or savepoints.
func (m *TxManager) Transaction(ctx context.Context, fn func(ctx context.Context) error) error {
	if _, ok := ctx.Value(txKey{m}).(*sql.Tx); ok {
		return fn(ctx)
	}
	tx, err := m.pool.BeginTx(ctx, nil)
	if err != nil {
		return txError(ctx, err, "begin transaction")
	}
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback()
		}
	}()
	if err := fn(context.WithValue(ctx, txKey{m}, tx)); err != nil {
		return err
	}
	// The driver learns of ctx's end a little after ctx does: do not commit
	// what a request cut by its deadline wrote.
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("commit transaction: %w", err)
	}
	committed = true
	if err := tx.Commit(); err != nil {
		return txError(ctx, err, "commit transaction")
	}
	return nil
}

// txError classifies a failure to begin or commit: ctx's error when ctx is
// done, the cause staying in the message; errx.ErrDatabase otherwise.
func txError(ctx context.Context, err error, detail string) error {
	if ctxErr := ctx.Err(); ctxErr != nil {
		return fmt.Errorf("%s: %w (%v)", detail, ctxErr, err)
	}
	return errx.ErrDatabase.Wrap(err, detail)
}
