package db

import (
	"context"
	"fmt"

	"gorm.io/gorm"

	"github.com/hongling2511/corekit/errx"
)

// TxManager runs functions in database transactions and gives stores the
// connection to use. Transaction puts its transaction in the context it
// hands the function; Conn takes it from there, or the pool when there is
// none. A store that always gets its connection from Conn therefore runs
// in the caller's transaction, if any, with one version of each method:
// the transaction's boundary lies with the caller (the service layer),
// which store and handler know nothing of.
//
// Stores and the code that calls Transaction share one manager: a
// transaction is found only by the manager that began it.
type TxManager struct {
	db *gorm.DB
}

// NewTxManager returns a transaction manager over the pool g.
func NewTxManager(g *gorm.DB) *TxManager { return &TxManager{db: g} }

// txKey is the context key of the transaction m began.
type txKey struct{ m *TxManager }

// Transaction runs fn in a transaction: fn's context carries it, for Conn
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
	if _, ok := ctx.Value(txKey{m}).(*gorm.DB); ok {
		return fn(ctx)
	}
	tx := m.db.WithContext(ctx).Begin()
	if tx.Error != nil {
		return txError(ctx, tx.Error, "begin transaction")
	}
	committed := false
	defer func() {
		if !committed {
			tx.Rollback()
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
	if err := tx.Commit().Error; err != nil {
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

// Conn returns the connection a store runs its statements on, bound to
// ctx: the transaction of this manager ctx carries, or else the pool.
func (m *TxManager) Conn(ctx context.Context) *gorm.DB {
	if tx, ok := ctx.Value(txKey{m}).(*gorm.DB); ok {
		return tx.WithContext(ctx)
	}
	return m.db.WithContext(ctx)
}
