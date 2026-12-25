package main_test

import (
	"io"
	"net"
	"net/http"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/hongling2511/corekit/testkit"
)

// never is a reload interval no test reaches: only notices bring changes.
const never = "--authz.reload_interval=1h"

// startReplica starts another instance of z on the same database, with
// args, and returns z's view of it: the same users and tokens.
func (z *authzed) startReplica(t *testing.T, args ...string) *authzed {
	t.Helper()
	b := *z
	b.s, b.base = startHTTPOn(t, z.dsn, nil, append(append(z.d.args(z.dsn), authzArgs...), args...)...)
	return &b
}

// eventually checks that the answer to GET /users as the user name becomes
// status within the time given.
func (z *authzed) eventually(t *testing.T, name string, status int, within time.Duration, msg string) {
	t.Helper()
	deadline := time.Now().Add(within)
	for {
		got := z.as(t, name, http.MethodGet, "/users", "").Status
		if got == status {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s: GET /users as %s still answers %d after %s, want %d", msg, name, got, within, status)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestARuleChangedOnOneInstanceTakesEffectOnAnother(t *testing.T) {
	t.Parallel()
	forEachDriver(t, func(t *testing.T, d *driver) {
		srv := testkit.StartRedis(t.Context(), t)
		a := startAuthz(t, d, map[string]string{"root": "admin", "ada": ""}, "--redis.addr="+srv.Addr(), never)
		b := a.startReplica(t, "--redis.addr="+srv.Addr(), never)
		assertPermissionDenied(t, b.as(t, "ada", http.MethodGet, "/users", ""))

		grant := a.addRule(t, "root", "g", a.users["ada"].ID, "member")
		b.eventually(t, "ada", http.StatusOK, 5*time.Second, "granted on a")

		testkit.AssertOK(t, a.as(t, "root", http.MethodDelete, "/authz/rules/"+grant.ID, ""), nil)
		b.eventually(t, "ada", http.StatusForbidden, 5*time.Second, "taken back on a")

		// And the other way round.
		b.addRule(t, "root", "g", a.users["ada"].ID, "member")
		a.eventually(t, "ada", http.StatusOK, 5*time.Second, "granted on b")

		stop(t, a.s)
		stop(t, b.s)
	})
}

func TestARuleChangeReachesOtherInstancesByReloadWhenNoticesAreBlocked(t *testing.T) {
	t.Parallel()
	// Redis answers every command but refuses the pub/sub channels: the
	// notices, and they alone, are lost.
	srv := testkit.StartRedis(t.Context(), t)
	require.NoError(t, redisClient(t, srv).Do(t.Context(), "ACL", "SETUSER", "default", "resetchannels").Err())
	a := startAuthz(t, mysqlDriver, map[string]string{"root": "admin", "ada": "member"}, "--redis.addr="+srv.Addr(), never)
	b := a.startReplica(t, "--redis.addr="+srv.Addr(), "--authz.reload_interval=1s")
	c := a.startReplica(t, "--redis.addr="+srv.Addr(), never)
	testkit.AssertOK(t, b.as(t, "ada", http.MethodGet, "/users", ""), nil)

	a.addRule(t, "root", "g", a.users["root"].ID, "member") // any change: a says it could not tell the others
	a.s.waitFor(t, "authorization rule change not announced", "")
	revokeRole(t, a, a.users["ada"].ID)

	assertPermissionDenied(t, a.as(t, "ada", http.MethodGet, "/users", ""))
	b.eventually(t, "ada", http.StatusForbidden, 5*time.Second, "taken back on a, with a 1s reload interval")
	testkit.AssertOK(t, c.as(t, "ada", http.MethodGet, "/users", ""), nil) // no notice got through to c
}

// revokeRole deletes, as root through z, the role grants of the user with id.
func revokeRole(t *testing.T, z *authzed, id string) {
	t.Helper()
	var rules struct {
		Items []authzRule `json:"items"`
	}
	require.True(t, testkit.AssertOK(t, z.as(t, "root", http.MethodGet, "/authz/rules", ""), &rules))
	for _, r := range rules.Items {
		if r.Type == "g" && r.Values[0] == id {
			testkit.AssertOK(t, z.as(t, "root", http.MethodDelete, "/authz/rules/"+r.ID, ""), nil)
		}
	}
}

func TestAuthorizationOutlivesARedisOutageAndSyncsAfterIt(t *testing.T) {
	t.Parallel()
	srv := testkit.StartRedis(t.Context(), t)
	link := startLink(t, srv.Addr())
	a := startAuthz(t, mysqlDriver, map[string]string{"root": "admin", "ada": "member", "bob": ""}, "--redis.addr="+link.addr, never)
	b := a.startReplica(t, "--redis.addr="+link.addr, never)
	bob := a.users["bob"].ID

	link.cut()

	// Both keep deciding, and a keeps taking changes.
	for _, z := range []*authzed{a, b} {
		testkit.AssertOK(t, z.as(t, "ada", http.MethodGet, "/users", ""), nil)
		assertPermissionDenied(t, z.as(t, "bob", http.MethodGet, "/users", ""))
	}
	a.addRule(t, "root", "g", bob, "member")
	testkit.AssertOK(t, a.as(t, "bob", http.MethodGet, "/users", ""), nil)
	assertPermissionDenied(t, b.as(t, "bob", http.MethodGet, "/users", "")) // the notice was lost

	link.restore()

	b.eventually(t, "bob", http.StatusOK, 8*time.Second, "granted on a during the outage")
}

func TestARuleWrittenToTheDatabaseTakesEffectWithoutRedisOrARestart(t *testing.T) {
	t.Parallel()
	z := startAuthz(t, mysqlDriver, map[string]string{"ada": ""}, "--authz.reload_interval=1s")
	assertPermissionDenied(t, z.as(t, "ada", http.MethodGet, "/users", ""))

	z.d.exec(t, z.dsn, "INSERT INTO authz_rules (type, v0, v1) VALUES ('g', '"+z.users["ada"].ID+"', 'admin')")

	z.eventually(t, "ada", http.StatusOK, 5*time.Second, "granted in the database")
}

func TestTheRulesInForceStayWhenAReloadFails(t *testing.T) {
	t.Parallel()
	z := startAuthz(t, mysqlDriver, map[string]string{"ada": "member"}, "--authz.reload_interval=200ms")

	z.d.exec(t, z.dsn, "INSERT INTO authz_rules (type, v0) VALUES ('x', 'no such type')")

	z.s.waitFor(t, "authorization rules not reloaded", "")
	testkit.AssertOK(t, z.as(t, "ada", http.MethodGet, "/users", ""), nil)
}

func TestTheReloadIntervalMustBePositive(t *testing.T) {
	t.Parallel()
	for _, v := range []string{"0s", "-1s"} {
		r := run(t, nil, "config", "print", "--authz.reload_interval="+v)

		assert.NotEqual(t, 0, r.code, v)
		assert.Contains(t, r.stderr, "authz.reload_interval: invalid value "+v, v)
	}
}

// link is a TCP proxy in front of a server whose connections a test can
// cut, refusing new ones, and restore.
type link struct {
	addr string

	mu    sync.Mutex
	down  bool
	conns map[net.Conn]bool
}

func startLink(t *testing.T, target string) *link {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	l := &link{addr: ln.Addr().String(), conns: map[net.Conn]bool{}}
	var copies sync.WaitGroup
	t.Cleanup(func() {
		_ = ln.Close()
		l.cut()
		copies.Wait()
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
			if !l.add(c, s) {
				continue
			}
			for _, p := range [][2]net.Conn{{c, s}, {s, c}} {
				copies.Go(func() {
					_, _ = io.Copy(p[0], p[1])
					_ = p[0].Close()
					_ = p[1].Close()
				})
			}
		}
	}()
	return l
}

// add keeps the two ends of a connection, or closes them while the link is down.
func (l *link) add(ends ...net.Conn) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, c := range ends {
		if l.down {
			_ = c.Close()
			continue
		}
		l.conns[c] = true
	}
	return !l.down
}

func (l *link) cut() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.down = true
	for c := range l.conns {
		_ = c.Close()
	}
	clear(l.conns)
}

func (l *link) restore() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.down = false
}
