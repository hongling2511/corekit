package main

import (
	"bytes"
	"context"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/hongling2511/corekit/db"
	"github.com/hongling2511/corekit/obs"
	"github.com/hongling2511/corekit/testkit"
)

func TestADatabaseCallOutsideAnySpanIsStillTraced(t *testing.T) {
	// A background job reads users with a plain context, no request around
	// it: its database calls are traces of their own.
	ctx := context.Background()
	mysql, err := testkit.StartMySQL(ctx)
	require.NoError(t, err)
	t.Cleanup(func() { _ = mysql.Terminate(ctx) })
	var mu sync.Mutex
	var exported [][]byte
	recv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		exported = append(exported, body)
		mu.Unlock()
		w.Header().Set("Content-Type", "application/x-protobuf")
	}))
	t.Cleanup(recv.Close)
	tracer, err := obs.NewTracer(ctx, &obs.TracingOptions{Endpoint: recv.URL + "/v1/traces"}, "test")
	require.NoError(t, err)
	opts := db.NewOptions()
	opts.DSN = mysql.NewDatabase(ctx, t)
	g, err := db.Open(ctx, opts, tracer)
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close(ctx, g) })
	migrations, err := fs.Sub(migrationFiles, "migrations")
	require.NoError(t, err)
	require.NoError(t, db.Migrate(ctx, g, migrations))

	_, err = newUserDBStore(g).List(ctx)

	require.NoError(t, err)
	require.NoError(t, tracer.Stop(ctx))
	mu.Lock()
	defer mu.Unlock()
	assert.True(t, bytes.Contains(bytes.Join(exported, nil), []byte("db.query")), "the query was exported as a span")
}
