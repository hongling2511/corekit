package main

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/hongling2511/corekit/db"
	"github.com/hongling2511/corekit/httpx"
	"github.com/hongling2511/corekit/log"
	"github.com/hongling2511/corekit/obs"
	"github.com/hongling2511/corekit/testkit"
)

// panickingSecretStore is a secretStore whose first Create panics; the
// calls after it go to the store it wraps. It exists only in this test:
// the service has no fault injection of its own.
type panickingSecretStore struct {
	secretStore
	panicked atomic.Bool
}

func (s *panickingSecretStore) Create(ctx context.Context, userID, name string) (Secret, error) {
	if s.panicked.CompareAndSwap(false, true) {
		panic("secret store exploded")
	}
	return s.secretStore.Create(ctx, userID, name)
}

// syncBuffer is a bytes.Buffer safe for the log's concurrent writes.
type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// The sample's own handlers, services and database stores, assembled as
// serve does on a single-connection pool, but with a secret store that
// panics once: the panic in the middle of creating a user is answered as
// an internal error, and the user's insert is rolled back.
func TestAPanicInTheMiddleOfCreatingAUserRollsItBack(t *testing.T) {
	for _, d := range []struct {
		driver, sqlDriver string
		start             func(context.Context) (dbServer, error)
	}{
		{"mysql", "mysql", func(ctx context.Context) (dbServer, error) { return testkit.StartMySQL(ctx) }},
		{"postgres", "pgx", func(ctx context.Context) (dbServer, error) { return testkit.StartPostgres(ctx) }},
	} {
		t.Run(d.driver, func(t *testing.T) {
			ctx := context.Background()
			srv, err := d.start(ctx)
			require.NoError(t, err)
			t.Cleanup(func() { _ = srv.Terminate(ctx) })
			testAPanicInTheMiddleOfCreatingAUserRollsItBack(t, d.driver, d.sqlDriver, srv.NewDatabase(t.Context(), t))
		})
	}
}

func testAPanicInTheMiddleOfCreatingAUserRollsItBack(t *testing.T, driver, sqlDriver, dsn string) {
	ctx := context.Background()
	opts := db.NewOptions()
	opts.Driver = driver
	opts.DSN = dsn
	opts.MaxOpenConns = 1 // a transaction left open would keep the only connection
	g, err := db.Open(ctx, opts, nil)
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close(ctx, g) })
	files, err := migrations(driver)
	require.NoError(t, err)
	require.NoError(t, db.Migrate(ctx, g, files))

	var logs syncBuffer
	defaultLogger := slog.Default()
	slog.SetDefault(slog.New(log.NewContextHandler(slog.NewJSONHandler(&logs, nil))))
	t.Cleanup(func() { slog.SetDefault(defaultLogger) })
	gin.SetMode(gin.ReleaseMode)
	tracer, err := obs.NewTracer(ctx, obs.NewTracingOptions(), "test")
	require.NoError(t, err)
	t.Cleanup(func() { _ = tracer.Stop(ctx) })
	tx := db.NewTxManager(g)
	users := &userHandler{svc: newUserService(tx, newUserDBStore(tx), newUserDBStore(tx), &panickingSecretStore{secretStore: newSecretDBStore(tx)})}
	server := httptest.NewServer(httpx.New(httpx.NewOptions(), tracer, obs.NewMetrics(), users.routes))
	t.Cleanup(server.Close)

	r := testkit.Do(t.Context(), t, http.MethodPost, server.URL+"/users", `{"name": "ada"}`)

	testkit.AssertFail(t, r, http.StatusInternalServerError, 100001, "internal error")
	assert.NotContains(t, r.Raw, "exploded", "the panic stays out of the response")
	var recovered map[string]any
	for _, line := range strings.Split(logs.String(), "\n") {
		var l map[string]any
		if json.Unmarshal([]byte(line), &l) == nil && l["msg"] == "panic recovered" {
			recovered = l
		}
	}
	require.NotNil(t, recovered, "logs: %s", logs.String())
	assert.Equal(t, "secret store exploded", recovered["panic"])
	assert.Equal(t, r.Body.TraceID, recovered["trace_id"], "the panic's log line belongs to the request")
	count := func(table string) int {
		observer, err := sql.Open(sqlDriver, opts.DSN)
		require.NoError(t, err)
		defer func() { _ = observer.Close() }()
		var n int
		require.NoError(t, observer.QueryRowContext(ctx, "SELECT COUNT(*) FROM "+table).Scan(&n))
		return n
	}
	assert.Equal(t, 0, count("users"), "the user's insert was rolled back")
	assert.Equal(t, 0, count("secrets"))

	var bob User
	next, cancel := context.WithTimeout(t.Context(), 10*time.Second) // not forever, should the connection be kept
	defer cancel()
	testkit.AssertOK(t, testkit.Do(next, t, http.MethodPost, server.URL+"/users", `{"name": "bob"}`), &bob)
	assert.Equal(t, 1, count("users"), "the only connection went back to the pool")
	assert.Equal(t, 1, count("secrets"))
}
