package db

import (
	"errors"
	"fmt"

	"gorm.io/gorm"
)

// spanEndKey is where the before callback leaves the end of its span for
// the after callback.
const spanEndKey = "corekit:span_end"

// registrar is a gorm callback position, such as Query().Before("gorm:query").
type registrar interface {
	Register(name string, fn func(*gorm.DB)) error
}

// registerTracing wraps every kind of gorm call (create, query, update,
// delete, row, raw) in a client span named "db.<kind>", a child of the span
// of the statement's context.
func registerTracing(g *gorm.DB, tracer Tracer, system string) error {
	cb := g.Callback()
	for _, h := range []struct {
		kind          string
		before, after registrar
	}{
		{"create", cb.Create().Before("gorm:create"), cb.Create().After("gorm:create")},
		{"query", cb.Query().Before("gorm:query"), cb.Query().After("gorm:query")},
		{"update", cb.Update().Before("gorm:update"), cb.Update().After("gorm:update")},
		{"delete", cb.Delete().Before("gorm:delete"), cb.Delete().After("gorm:delete")},
		{"row", cb.Row().Before("gorm:row"), cb.Row().After("gorm:row")},
		{"raw", cb.Raw().Before("gorm:raw"), cb.Raw().After("gorm:raw")},
	} {
		name := "db." + h.kind
		err := h.before.Register("corekit:trace_before_"+h.kind, func(tx *gorm.DB) {
			ctx, end := tracer.StartClientSpan(tx.Statement.Context, name)
			tx.Statement.Context = ctx
			tx.InstanceSet(spanEndKey, end)
		})
		if err == nil {
			err = h.after.Register("corekit:trace_after_"+h.kind, func(tx *gorm.DB) { endSpan(tx, system) })
		}
		if err != nil {
			return fmt.Errorf("register tracing: %w", err)
		}
	}
	return nil
}

// endSpan ends the span the before callback started; system is the
// db.system.name of the database.
func endSpan(tx *gorm.DB, system string) {
	v, _ := tx.InstanceGet(spanEndKey)
	end, ok := v.(func(error, map[string]string))
	if !ok {
		return
	}
	err := tx.Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		err = nil // a lookup that finds nothing is a successful call
	}
	end(err, map[string]string{
		"db.system.name":     system,
		"db.collection.name": tx.Statement.Table,
		"db.query.text":      tx.Statement.SQL.String(), // placeholders, never values
	})
}
