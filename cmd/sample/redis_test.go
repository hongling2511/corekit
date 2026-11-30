package main_test

import (
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/hongling2511/corekit/testkit"
)

// redisClient returns a client of srv for the test to look at Redis itself.
func redisClient(t *testing.T, srv *testkit.Redis) *redis.Client {
	t.Helper()
	c := redis.NewClient(&redis.Options{Addr: srv.Addr()})
	t.Cleanup(func() { _ = c.Close() })
	return c
}

// cachedUser returns the cache entry of the user with id, "" when there is none.
func cachedUser(t *testing.T, rdb *redis.Client, id string) string {
	t.Helper()
	v, err := rdb.Get(t.Context(), "sample:user:"+id).Result()
	if errors.Is(err, redis.Nil) {
		return ""
	}
	require.NoError(t, err)
	return v
}

type user struct{ ID, Name string }

// getUser reads the user with id through the sample at base.
func getUser(t *testing.T, base, id string) testkit.Response {
	t.Helper()
	return request(t, http.MethodGet, base+"/users/"+id, "")
}

// stop stops the sample s and checks that it exits cleanly.
func stop(t *testing.T, s *serving) {
	t.Helper()
	require.NoError(t, s.Signal(t.Context(), syscall.SIGTERM))
	code, _ := s.exit(t)
	require.Equal(t, 0, code, s.Stderr())
}

func TestUserReadsGoThroughTheRedisCache(t *testing.T) {
	srv := testkit.StartRedis(t.Context(), t)
	rdb := redisClient(t, srv)
	_, base := startHTTP(t, nil, "--redis.addr="+srv.Addr())
	var ada user
	testkit.AssertOK(t, request(t, http.MethodPost, base+"/users", `{"name":"ada"}`), &ada)

	var first user
	testkit.AssertOK(t, getUser(t, base, ada.ID), &first)

	assert.Equal(t, "ada", first.Name)
	assert.JSONEq(t, `{"id":"`+ada.ID+`","name":"ada"}`, cachedUser(t, rdb, ada.ID), "the first read filled the cache")
	ttl, err := rdb.TTL(t.Context(), "sample:user:"+ada.ID).Result()
	require.NoError(t, err)
	assert.Positive(t, ttl, "cached entries expire")

	// A later read is served from the cache, not the database.
	require.NoError(t, rdb.Set(t.Context(), "sample:user:"+ada.ID, `{"id":"`+ada.ID+`","name":"from cache"}`, 0).Err())
	var second user
	testkit.AssertOK(t, getUser(t, base, ada.ID), &second)
	assert.Equal(t, "from cache", second.Name)
}

func TestUpdatesAndDeletesDropTheCachedUser(t *testing.T) {
	srv := testkit.StartRedis(t.Context(), t)
	rdb := redisClient(t, srv)
	_, base := startHTTP(t, nil, "--redis.addr="+srv.Addr())
	var ada, got user
	testkit.AssertOK(t, request(t, http.MethodPost, base+"/users", `{"name":"ada"}`), &ada)
	testkit.AssertOK(t, getUser(t, base, ada.ID), nil)
	require.NotEmpty(t, cachedUser(t, rdb, ada.ID), "cached by the read")

	testkit.AssertOK(t, request(t, http.MethodPut, base+"/users/"+ada.ID, `{"name":"ada lovelace"}`), nil)

	assert.Empty(t, cachedUser(t, rdb, ada.ID), "the update dropped the entry")
	testkit.AssertOK(t, getUser(t, base, ada.ID), &got)
	assert.Equal(t, "ada lovelace", got.Name)
	require.NotEmpty(t, cachedUser(t, rdb, ada.ID), "cached again by the read")

	testkit.AssertOK(t, request(t, http.MethodDelete, base+"/users/"+ada.ID, ""), nil)

	assert.Empty(t, cachedUser(t, rdb, ada.ID), "the delete dropped the entry")
	testkit.AssertFail(t, getUser(t, base, ada.ID), http.StatusNotFound, 110001, "user not found")
}

func TestAChangeMadeByOneProcessIsReadByAnother(t *testing.T) {
	// Two replicas share the database and Redis: a change made through one
	// drops the entry the other cached.
	srv := testkit.StartRedis(t.Context(), t)
	dsn := migratedDatabase(t)
	_, a := startHTTP(t, nil, "--db.dsn="+dsn, "--redis.addr="+srv.Addr())
	_, b := startHTTP(t, nil, "--db.dsn="+dsn, "--redis.addr="+srv.Addr())
	var ada, got user
	testkit.AssertOK(t, request(t, http.MethodPost, a+"/users", `{"name":"ada"}`), &ada)
	testkit.AssertOK(t, getUser(t, a, ada.ID), nil) // a caches ada

	testkit.AssertOK(t, request(t, http.MethodPut, b+"/users/"+ada.ID, `{"name":"ada lovelace"}`), nil)

	testkit.AssertOK(t, getUser(t, a, ada.ID), &got)
	assert.Equal(t, "ada lovelace", got.Name, "a reads b's update")

	testkit.AssertOK(t, request(t, http.MethodDelete, b+"/users/"+ada.ID, ""), nil)

	testkit.AssertFail(t, getUser(t, a, ada.ID), http.StatusNotFound, 110001, "user not found")
}

func TestARestartedSampleReadsNoStaleUserFromTheCache(t *testing.T) {
	// Redis keeps what the previous process cached; the users it holds must
	// still be the database's after the restart and every change.
	srv := testkit.StartRedis(t.Context(), t)
	rdb := redisClient(t, srv)
	dsn := migratedDatabase(t)
	s, base := startHTTP(t, nil, "--db.dsn="+dsn, "--redis.addr="+srv.Addr())
	var ada, got user
	testkit.AssertOK(t, request(t, http.MethodPost, base+"/users", `{"name":"ada"}`), &ada)
	testkit.AssertOK(t, getUser(t, base, ada.ID), nil)
	require.JSONEq(t, `{"id":"`+ada.ID+`","name":"ada"}`, cachedUser(t, rdb, ada.ID), "cached before the restart")
	stop(t, s)

	_, base = startHTTP(t, nil, "--db.dsn="+dsn, "--redis.addr="+srv.Addr())

	testkit.AssertOK(t, getUser(t, base, ada.ID), &got)
	assert.Equal(t, "ada", got.Name)
	testkit.AssertOK(t, request(t, http.MethodPut, base+"/users/"+ada.ID, `{"name":"ada lovelace"}`), nil)
	testkit.AssertOK(t, getUser(t, base, ada.ID), &got)
	assert.Equal(t, "ada lovelace", got.Name, "not the previous process's entry")
	testkit.AssertOK(t, request(t, http.MethodDelete, base+"/users/"+ada.ID, ""), nil)
	testkit.AssertFail(t, getUser(t, base, ada.ID), http.StatusNotFound, 110001, "user not found")
}

func TestReadyzFailsOnceRedisStopsWhileLivezStaysUp(t *testing.T) {
	srv := testkit.StartRedis(t.Context(), t)
	_, _, admin := startBoth(t, nil, "--redis.addr="+srv.Addr())

	status, body := get(t, admin+"/readyz")
	require.Equal(t, http.StatusOK, status, "ready while Redis answers: %s", body)

	srv.Stop(t.Context(), t)

	status, body = get(t, admin+"/readyz")
	assert.Equal(t, http.StatusServiceUnavailable, status)
	assert.Contains(t, body, "redis: ")
	status, _ = get(t, admin+"/livez")
	assert.Equal(t, http.StatusOK, status, "the process is still alive")
}

func TestRedisClientLogsGoToTheProcessLog(t *testing.T) {
	srv := testkit.StartRedis(t.Context(), t)
	s, _, admin := startBoth(t, nil, "--redis.addr="+srv.Addr())
	srv.Stop(t.Context(), t)

	status, _ := get(t, admin+"/readyz") // the pool fails to dial and logs it
	require.Equal(t, http.StatusServiceUnavailable, status)

	l := s.waitFor(t, "redis client", "")
	assert.Contains(t, l.raw, `"level":"WARN"`)
	assert.Contains(t, l.raw, "failed to dial")
	stop(t, s)
	assert.Empty(t, s.Stderr(), "nothing bypasses the process log")
	for _, l := range s.seen() {
		assert.True(t, json.Valid([]byte(l.raw)), "a JSON log line: %s", l.raw)
	}
}

func TestRedisCallsAreSpansInTheRequestTrace(t *testing.T) {
	srv := testkit.StartRedis(t.Context(), t)
	recv := startOTLPReceiver(t, 0)
	s, base, admin := startBoth(t, nil, "--redis.addr="+srv.Addr(), "--tracing.endpoint="+recv.root+"/v1/traces")
	var ada user
	testkit.AssertOK(t, request(t, http.MethodPost, base+"/users", `{"name":"ada"}`), &ada)

	r := getUser(t, base, ada.ID) // a cache miss: GET, the database, then SET
	testkit.AssertOK(t, r, nil)
	status, _ := get(t, admin+"/readyz") // pings Redis outside any request
	require.Equal(t, http.StatusOK, status)
	stop(t, s)

	var all []span
	for _, e := range recv.got() {
		all = append(all, decodeSpans(t, e.body)...)
	}
	var server span
	var roots []string
	for _, sp := range all {
		if sp.parentID == "" {
			roots = append(roots, sp.name)
		}
		if sp.traceID == r.Body.TraceID && sp.name == "GET /users/:id" {
			server = sp
		}
	}
	assert.ElementsMatch(t, []string{"POST /users", "GET /users/:id"}, roots, "only the requests start traces")
	require.NotEmpty(t, server.spanID, "the request's server span was exported")
	// The calls are children of the request's span; opening a connection
	// adds its handshake (HELLO, ...) under the command that needed it.
	var children []string
	for _, sp := range all {
		if sp.parentID == server.spanID {
			children = append(children, sp.name)
			assert.Equal(t, uint64(3), sp.kind, "%s is a client span", sp.name)
		}
	}
	assert.ElementsMatch(t, []string{"redis GET", "db.query", "redis SET"}, children)
}

func TestUserReadsFallBackToTheDatabaseWhenRedisIsDown(t *testing.T) {
	srv := testkit.StartRedis(t.Context(), t)
	s, base := startHTTP(t, nil, "--redis.addr="+srv.Addr())
	var ada, got user
	testkit.AssertOK(t, request(t, http.MethodPost, base+"/users", `{"name":"ada"}`), &ada)
	srv.Stop(t.Context(), t)

	r := getUser(t, base, ada.ID)

	testkit.AssertOK(t, r, &got)
	assert.Equal(t, "ada", got.Name)
	l := s.waitFor(t, "user cache read failed", "")
	assert.Contains(t, l.raw, `"level":"WARN"`)
	assert.Contains(t, l.raw, `"trace_id":"`+r.Body.TraceID+`"`)
}

func TestRedisPasswordIsRedactedWhenPrinted(t *testing.T) {
	got := printedConfig(t, nil, "--redis.addr=redis:6379", "--redis.password=hunter2")

	assert.Equal(t, "redis:6379", got["redis.addr"])
	assert.Equal(t, "******", got["redis.password"])
}

func TestInvalidRedisOptionsAreRejected(t *testing.T) {
	for _, tt := range []struct {
		args []string
		want string
	}{
		{[]string{"--redis.addr=redis"}, "redis.addr"},
		{[]string{"--redis.addr=redis:"}, "redis.addr"},
		{[]string{"--redis.db=-1"}, "redis.db"},
		{[]string{"--redis.pool_size=-1"}, "redis.pool_size"},
	} {
		t.Run(strings.Join(tt.args, " "), func(t *testing.T) {
			r := run(t, nil, append([]string{"serve", "--http.addr=127.0.0.1:0"}, tt.args...)...)

			assert.NotEqual(t, 0, r.code)
			assert.Contains(t, r.stderr, tt.want)
		})
	}
}

func TestReadyzFailsInTimeWhenRedisNeverAnswers(t *testing.T) {
	// A server that accepts connections and never answers them.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	done := make(chan struct{})
	go func() {
		defer close(done)
		var held []net.Conn // kept open, unanswered, until the listener closes
		for {
			c, err := ln.Accept()
			if err != nil {
				for _, c := range held {
					_ = c.Close()
				}
				return
			}
			held = append(held, c)
		}
	}()
	t.Cleanup(func() {
		_ = ln.Close()
		<-done
	})
	_, _, admin := startBoth(t, nil, "--redis.addr="+ln.Addr().String(), "--admin.readiness_timeout=300ms")

	began := time.Now()
	status, body := get(t, admin+"/readyz")

	assert.Equal(t, http.StatusServiceUnavailable, status)
	assert.Contains(t, body, "redis: ")
	assert.Less(t, time.Since(began), 2*time.Second, "the probe ends at the readiness timeout")
}
