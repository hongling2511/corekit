package main_test

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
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
	t.Parallel()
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
	t.Parallel()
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
	t.Parallel()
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
	t.Parallel()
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

	// The first probe may fail on the connection the pool already holds,
	// and drop it, before its deadline leaves time to dial; the second has
	// none to reuse: the pool fails to dial and logs it.
	for range 2 {
		status, _ := get(t, admin+"/readyz")
		require.Equal(t, http.StatusServiceUnavailable, status)
	}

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
	t.Parallel()
	srv := testkit.StartRedis(t.Context(), t)
	recv := startOTLPReceiver(t, 0)
	s, base, admin := startBoth(t, nil, "--redis.addr="+srv.Addr(), "--tracing.endpoint="+recv.root+"/v1/traces")
	// Probed before any request, as a deployment does: the probe opens the
	// first connection to Redis, handshake included, outside any request.
	status, _ := get(t, admin+"/readyz")
	require.Equal(t, http.StatusOK, status)
	var ada user
	testkit.AssertOK(t, request(t, http.MethodPost, base+"/users", `{"name":"ada"}`), &ada)

	r := getUser(t, base, ada.ID) // a cache miss: MGET, the database, then the fill script
	testkit.AssertOK(t, r, nil)
	status, _ = get(t, admin+"/readyz")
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
	assert.ElementsMatch(t, []string{"redis MGET", "db.query", "redis EVAL"}, children)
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
	t.Parallel()
	got := printedConfig(t, nil, "--redis.addr=redis:6379", "--redis.password=hunter2")

	assert.Equal(t, "redis:6379", got["redis.addr"])
	assert.Equal(t, "******", got["redis.password"])
}

func TestInvalidRedisOptionsAreRejected(t *testing.T) {
	t.Parallel()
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

// fillGate is a TCP proxy in front of Redis that holds the first command
// writing the cache entry key (a SET or a script) until released, so a
// test can change the user while a cache fill is on its way. It reads the
// client's bytes as whole RESP commands, however TCP splits them.
type fillGate struct {
	addr    string
	held    chan struct{} // closed once the fill is held
	release func()
}

func startFillGate(t *testing.T, target, key string) *fillGate {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	released := make(chan struct{})
	g := &fillGate{addr: ln.Addr().String(), held: make(chan struct{}), release: sync.OnceFunc(func() { close(released) })}
	var once sync.Once
	isFill := func(args []string) bool {
		if len(args) < 2 {
			return false
		}
		switch strings.ToUpper(args[0]) {
		case "SET":
			return args[1] == key
		case "EVAL":
			return slices.Contains(args[1:], key)
		}
		return false
	}
	var conns sync.WaitGroup
	t.Cleanup(func() {
		g.release()
		_ = ln.Close()
		conns.Wait()
	})
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			s, err := net.Dial("tcp", target)
			if err != nil {
				_ = c.Close()
				continue
			}
			conns.Add(2)
			go func() {
				defer conns.Done()
				_, _ = io.Copy(c, s)
				_ = c.Close()
			}()
			go func() {
				defer conns.Done()
				defer func() { _ = s.Close() }()
				r := bufio.NewReader(c)
				for {
					raw, args, err := readRESPCommand(r)
					if err != nil {
						return
					}
					hold := false
					if isFill(args) {
						once.Do(func() { hold = true })
					}
					if hold {
						close(g.held)
						<-released
					}
					if _, err := s.Write(raw); err != nil {
						return
					}
				}
			}()
		}
	}()
	return g
}

// readRESPCommand reads one command a client sends, an array of bulk
// strings, and returns its bytes and its arguments.
func readRESPCommand(r *bufio.Reader) (raw []byte, args []string, err error) {
	line := func() (string, error) {
		l, err := r.ReadString('\n')
		raw = append(raw, l...)
		return strings.TrimSuffix(l, "\r\n"), err
	}
	head, err := line()
	if err != nil {
		return nil, nil, err
	}
	n, err := strconv.Atoi(strings.TrimPrefix(head, "*"))
	if err != nil || !strings.HasPrefix(head, "*") {
		return nil, nil, fmt.Errorf("not a RESP array: %q", head)
	}
	for range n {
		h, err := line()
		if err != nil {
			return nil, nil, err
		}
		size, err := strconv.Atoi(strings.TrimPrefix(h, "$"))
		if err != nil || !strings.HasPrefix(h, "$") {
			return nil, nil, fmt.Errorf("not a RESP bulk string: %q", h)
		}
		b := make([]byte, size+2) // with its \r\n
		if _, err := io.ReadFull(r, b); err != nil {
			return nil, nil, err
		}
		raw = append(raw, b...)
		args = append(args, string(b[:size]))
	}
	return raw, args, nil
}

func TestALateCacheFillDoesNotReviveAChangedUser(t *testing.T) {
	t.Parallel()
	// A reads ada from the database and is about to cache her when B, a
	// replica on the same database and Redis, changes her: A's fill must
	// not bring the old ada back.
	for _, tt := range []struct {
		name, method, body string
		check              func(t *testing.T, r testkit.Response)
	}{
		{"delete", http.MethodDelete, "", func(t *testing.T, r testkit.Response) {
			testkit.AssertFail(t, r, http.StatusNotFound, 110001, "user not found")
		}},
		{"update", http.MethodPut, `{"name":"ada lovelace"}`, func(t *testing.T, r testkit.Response) {
			var got user
			testkit.AssertOK(t, r, &got)
			assert.Equal(t, "ada lovelace", got.Name)
		}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			srv := testkit.StartRedis(t.Context(), t)
			rdb := redisClient(t, srv)
			dsn := migratedDatabase(t)
			gate := startFillGate(t, srv.Addr(), "sample:user:1")
			_, a := startHTTP(t, nil, "--db.dsn="+dsn, "--redis.addr="+gate.addr)
			_, b := startHTTP(t, nil, "--db.dsn="+dsn, "--redis.addr="+srv.Addr())
			var ada user
			testkit.AssertOK(t, request(t, http.MethodPost, b+"/users", `{"name":"ada"}`), &ada)
			require.Equal(t, "1", ada.ID)

			read := make(chan int, 1)
			go func() {
				resp, err := http.Get(a + "/users/1")
				if err != nil {
					read <- 0
					return
				}
				_ = resp.Body.Close()
				read <- resp.StatusCode
			}()
			select {
			case <-gate.held:
			case <-time.After(10 * time.Second):
				t.Fatal("A never filled the cache")
			}
			testkit.AssertOK(t, request(t, tt.method, b+"/users/1", tt.body), nil)
			gate.release()
			require.Equal(t, http.StatusOK, <-read, "A's read, of the old ada")

			tt.check(t, getUser(t, b, "1"))
			if tt.name == "delete" {
				assert.Empty(t, cachedUser(t, rdb, "1"), "no entry for the deleted user")
			}
		})
	}
}

func TestNonCanonicalUserIDsNameNoUserWithOrWithoutRedis(t *testing.T) {
	t.Parallel()
	// "1:gen" is no user ID, though the cache keeps a key by that name
	// once user 1 has changed.
	srv := testkit.StartRedis(t.Context(), t)
	for name, args := range map[string][]string{"without Redis": nil, "with Redis": {"--redis.addr=" + srv.Addr()}} {
		t.Run(name, func(t *testing.T) {
			_, base := startHTTP(t, nil, args...)
			var ada user
			testkit.AssertOK(t, request(t, http.MethodPost, base+"/users", `{"name":"ada"}`), &ada)
			testkit.AssertOK(t, request(t, http.MethodPut, base+"/users/"+ada.ID, `{"name":"ada lovelace"}`), nil)

			for _, id := range []string{ada.ID + ":gen", "0" + ada.ID} {
				testkit.AssertFail(t, getUser(t, base, id), http.StatusNotFound, 110001, "user not found")
			}
		})
	}
}

func TestAnUnreadableCacheEntryIsReadFromTheDatabase(t *testing.T) {
	t.Parallel()
	srv := testkit.StartRedis(t.Context(), t)
	rdb := redisClient(t, srv)
	s, base := startHTTP(t, nil, "--redis.addr="+srv.Addr())
	var ada, got user
	testkit.AssertOK(t, request(t, http.MethodPost, base+"/users", `{"name":"ada"}`), &ada)
	require.NoError(t, rdb.Set(t.Context(), "sample:user:"+ada.ID, "not json", 0).Err())

	r := getUser(t, base, ada.ID)

	testkit.AssertOK(t, r, &got)
	assert.Equal(t, "ada", got.Name)
	l := s.waitFor(t, "user cache entry unreadable", "")
	assert.Contains(t, l.raw, `"level":"WARN"`)
	assert.Contains(t, l.raw, "invalid character", "the decoding error")
	assert.Contains(t, l.raw, `"trace_id":"`+r.Body.TraceID+`"`)
}
