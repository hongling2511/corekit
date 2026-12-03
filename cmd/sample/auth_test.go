package main_test

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"golang.org/x/crypto/bcrypt"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/hongling2511/corekit/testkit"
)

// testJWTKey is the JWT signing key the tests enable auth with.
const testJWTKey = "test-signing-key-0123456789abcdef"

type token struct {
	Token     string `json:"token"`
	ExpiresAt string `json:"expires_at"`
}

// authArgs are the arguments that enable the auth middleware, with its key.
var authArgs = []string{"--middleware.enabled=auth", "--auth.jwt.key=" + testJWTKey}

// startAuth starts serve on a fresh database twice: open, without the auth
// middleware, to create users, and with it enabled and args. It returns
// both base URLs and the second process.
func startAuth(t *testing.T, args ...string) (s *serving, open, base string) {
	t.Helper()
	s, open, base, _ = startAuthOn(t, args...)
	return s, open, base
}

// startAuthOn is startAuth that also returns the database's DSN.
func startAuthOn(t *testing.T, args ...string) (s *serving, open, base, dsn string) {
	t.Helper()
	dsn = migratedDatabase(t)
	_, open = startHTTPOn(t, dsn, nil)
	s, base = startHTTPOn(t, dsn, nil, append(slices.Clone(authArgs), args...)...)
	return s, open, base, dsn
}

// createUserWithPassword creates a user named name with password and returns it.
func createUserWithPassword(t *testing.T, base, name, password string, header ...string) user {
	t.Helper()
	var u user
	require.True(t, testkit.AssertOK(t, request(t, http.MethodPost, base+"/users", `{"name": "`+name+`", "password": "`+password+`"}`, header...), &u))
	return u
}

// login exchanges the user's ID and password for a token.
func login(t *testing.T, base, userID, password string) token {
	t.Helper()
	var tok token
	require.True(t, testkit.AssertOK(t, request(t, http.MethodPost, base+"/login", `{"user_id": "`+userID+`", "password": "`+password+`"}`), &tok))
	require.NotEmpty(t, tok.Token)
	return tok
}

func bearer(tok token) []string { return []string{"Authorization", "Bearer " + tok.Token} }

func TestLoginTokenLetsTheServiceKnowTheCurrentUser(t *testing.T) {
	t.Parallel()
	_, open, base := startAuth(t)
	ada := createUserWithPassword(t, open, "ada", "correct horse")
	createUserWithPassword(t, open, "bob", "battery staple")

	tok := login(t, base, ada.ID, "correct horse")
	var me user
	testkit.AssertOK(t, request(t, http.MethodGet, base+"/me", "", bearer(tok)...), &me)

	assert.Equal(t, ada, me)
}

// assertUnauthenticated checks r is the unauthenticated failure: 401, the
// envelope with code 100003 and null data.
func assertUnauthenticated(t *testing.T, r testkit.Response) {
	t.Helper()
	testkit.AssertFail(t, r, http.StatusUnauthorized, 100003, "unauthenticated")
}

func TestProtectedRoutesRejectRequestsWithoutValidCredentials(t *testing.T) {
	t.Parallel()
	_, open, base := startAuth(t, "--auth.jwt.ttl=1s")
	ada := createUserWithPassword(t, open, "ada", "correct horse")
	expired := login(t, base, ada.ID, "correct horse")
	time.Sleep(2100 * time.Millisecond) // past the 1s TTL, in whole seconds
	// Signed with the server's key but valid for an hour, unlike the server's own 1s tokens.
	valid := token{Token: mintToken(t, testJWTKey, ada.ID, time.Hour)}
	otherKey := mintToken(t, "another-signing-key-0123456789abcdef", ada.ID, time.Hour)

	for name, header := range map[string][]string{
		"no credentials":         nil,
		"expired token":          bearer(expired),
		"malformed token":        {"Authorization", "Bearer not-a-jwt"},
		"tampered token":         {"Authorization", "Bearer " + tamper(valid.Token)},
		"token signed elsewhere": {"Authorization", "Bearer " + otherKey},
		"unknown scheme":         {"Authorization", "Digest " + valid.Token},
		"wrong password":         basicAuth(ada.ID, "wrong"),
		"unknown user":           basicAuth("424242", "correct horse"),
	} {
		t.Run(name, func(t *testing.T) {
			for _, route := range []string{"/me", "/users", "/secrets", "/nowhere"} {
				r := request(t, http.MethodGet, base+route, "", header...)

				assertUnauthenticated(t, r)
				assert.Equal(t, r.Body.TraceID, r.Header.Get("X-Trace-Id"), route)
			}
		})
	}
	t.Run("the valid token passes", func(t *testing.T) {
		testkit.AssertOK(t, request(t, http.MethodGet, base+"/users", "", bearer(valid)...), nil)
	})
}

func TestLoginRejectsWrongCredentials(t *testing.T) {
	t.Parallel()
	_, open, base := startAuth(t)
	ada := createUserWithPassword(t, open, "ada", "correct horse")
	nopass := createUserWithPassword(t, open, "bob", "")

	for name, body := range map[string]string{
		"wrong password":        `{"user_id": "` + ada.ID + `", "password": "wrong"}`,
		"unknown user":          `{"user_id": "424242", "password": "correct horse"}`,
		"user without password": `{"user_id": "` + nopass.ID + `", "password": "x"}`,
	} {
		t.Run(name, func(t *testing.T) {
			assertUnauthenticated(t, request(t, http.MethodPost, base+"/login", body))
		})
	}
}

func basicAuth(user, password string) []string {
	return []string{"Authorization", "Basic " + base64.StdEncoding.EncodeToString([]byte(user+":"+password))}
}

// mintToken signs an HS256 token for userID with key, valid for ttl.
func mintToken(t *testing.T, key, userID string, ttl time.Duration) string {
	t.Helper()
	now := time.Now()
	s, err := jwt.NewWithClaims(jwt.SigningMethodHS256, jwt.MapClaims{
		"sub": userID, "iat": now.Unix(), "exp": now.Add(ttl).Unix(), "orig_iat": now.Unix(),
	}).SignedString([]byte(key))
	require.NoError(t, err)
	return s
}

// refresh exchanges tok for a new token.
func refresh(t *testing.T, base string, tok token) testkit.Response {
	t.Helper()
	return request(t, http.MethodPost, base+"/refresh", `{"token": "`+tok.Token+`"}`)
}

func TestRefreshIssuesANewTokenBeforeExpiry(t *testing.T) {
	t.Parallel()
	_, open, base := startAuth(t)
	ada := createUserWithPassword(t, open, "ada", "correct horse")
	first := login(t, base, ada.ID, "correct horse")
	time.Sleep(1100 * time.Millisecond) // a later second, so the new token differs

	var second token
	require.True(t, testkit.AssertOK(t, refresh(t, base, first), &second))

	assert.NotEqual(t, first.Token, second.Token)
	firstExp, err := time.Parse(time.RFC3339, first.ExpiresAt)
	require.NoError(t, err)
	secondExp, err := time.Parse(time.RFC3339, second.ExpiresAt)
	require.NoError(t, err)
	assert.True(t, secondExp.After(firstExp), "%s is not after %s", secondExp, firstExp)
	var me user
	testkit.AssertOK(t, request(t, http.MethodGet, base+"/me", "", bearer(second)...), &me)
	assert.Equal(t, ada, me)
}

func TestRefreshRejectsExpiredInvalidAndTooOldTokens(t *testing.T) {
	t.Parallel()
	t.Run("expired or invalid", func(t *testing.T) {
		_, open, base := startAuth(t, "--auth.jwt.ttl=1s")
		ada := createUserWithPassword(t, open, "ada", "correct horse")
		expired := login(t, base, ada.ID, "correct horse")
		time.Sleep(2100 * time.Millisecond)

		assertUnauthenticated(t, refresh(t, base, expired))
		assertUnauthenticated(t, refresh(t, base, token{Token: "not-a-jwt"}))
	})
	t.Run("past the refresh window", func(t *testing.T) {
		_, open, base := startAuth(t, "--auth.jwt.ttl=1h", "--auth.jwt.refresh_window=1s")
		ada := createUserWithPassword(t, open, "ada", "correct horse")
		tok := login(t, base, ada.ID, "correct horse")
		time.Sleep(2100 * time.Millisecond)

		assertUnauthenticated(t, refresh(t, base, tok))
		testkit.AssertOK(t, request(t, http.MethodGet, base+"/me", "", bearer(tok)...), nil) // still valid itself
	})
}

func TestRefreshReconfirmsTheUser(t *testing.T) {
	t.Parallel()
	t.Run("deleted since the login", func(t *testing.T) {
		_, open, base := startAuth(t)
		ada := createUserWithPassword(t, open, "ada", "correct horse")
		tok := login(t, base, ada.ID, "correct horse")
		testkit.AssertOK(t, refresh(t, base, tok), nil) // refreshable until then

		testkit.AssertOK(t, request(t, http.MethodDelete, open+"/users/"+ada.ID, ""), nil)

		assertUnauthenticated(t, refresh(t, base, tok))
	})
	t.Run("password changed since the login", func(t *testing.T) {
		_, open, base, dsn := startAuthOn(t)
		ada := createUserWithPassword(t, open, "ada", "correct horse")
		tok := login(t, base, ada.ID, "correct horse")
		testkit.AssertOK(t, refresh(t, base, tok), nil) // refreshable until then

		hash, err := bcrypt.GenerateFromPassword([]byte("battery staple"), bcrypt.MinCost)
		require.NoError(t, err)
		mysqlDriver.exec(t, dsn, "UPDATE users SET password_hash = '"+string(hash)+"' WHERE id = "+ada.ID)

		assertUnauthenticated(t, refresh(t, base, tok))
		testkit.AssertOK(t, refresh(t, base, login(t, base, ada.ID, "battery staple")), nil) // a new login's token is
	})
}

func TestTheConfiguredStrategyChoosesHowRequestsAuthenticate(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		strategy                  string
		basicOK, bearerOK, hmacOK bool
	}{
		{"auto", true, true, true}, // the default
		{"basic", true, false, false},
		{"jwt", false, true, false},
		{"hmac", false, false, true},
	} {
		t.Run(tt.strategy, func(t *testing.T) {
			_, open, base := startAuth(t, "--auth.strategy="+tt.strategy)
			ada := createUserWithPassword(t, open, "ada", "correct horse")
			tok := login(t, base, ada.ID, "correct horse")
			k := createAPIKey(t, open, ada.ID)

			for scheme, h := range map[string]struct {
				header []string
				ok     bool
			}{
				"basic":  {basicAuth(ada.ID, "correct horse"), tt.basicOK},
				"bearer": {bearer(tok), tt.bearerOK},
				"hmac":   {hmacAuth(t, k, http.MethodGet, base+"/me", "", time.Now()), tt.hmacOK},
			} {
				r := request(t, http.MethodGet, base+"/me", "", h.header...)
				if !h.ok {
					assertUnauthenticated(t, r)
					continue
				}
				var me user
				testkit.AssertOK(t, r, &me)
				assert.Equal(t, ada, me, scheme)
			}
		})
	}
}

func TestUnknownStrategyFailsStartupValidationNamingIt(t *testing.T) {
	t.Parallel()
	for _, command := range [][]string{{"serve", "--http.addr=127.0.0.1:0"}, {"version"}, {"config", "print"}} {
		t.Run(command[0], func(t *testing.T) {
			r := run(t, nil, append(command, "--auth.strategy=bogus")...)

			assert.NotEqual(t, 0, r.code)
			assert.Contains(t, r.stderr, `auth.strategy: unknown strategy "bogus"`)
			assert.Empty(t, r.stdout)
		})
	}
}

func TestEveryLogLineOfAnAuthenticatedRequestCarriesTheUserID(t *testing.T) {
	t.Parallel()
	s, open, base := startAuth(t, "--log.level=debug") // debug: the store's SQL is logged too
	ada := createUserWithPassword(t, open, "ada", "correct horse")
	tok := login(t, base, ada.ID, "correct horse")
	k := createAPIKey(t, open, ada.ID)

	// Basic checks the password, and hmac looks up the key, with a query of
	// its own, before the user is known.
	for scheme, header := range map[string][]string{
		"bearer": bearer(tok),
		"basic":  basicAuth(ada.ID, "correct horse"),
		"hmac":   hmacAuth(t, k, http.MethodGet, base+"/me", "", time.Now()),
	} {
		t.Run(scheme, func(t *testing.T) {
			r := request(t, http.MethodGet, base+"/me", "", header...)
			require.Equal(t, http.StatusOK, r.Status, r.Raw)

			var msgs []string
			for _, l := range requestLogs(t, s, r.Body.TraceID) {
				assert.Equal(t, ada.ID, userIDOf(t, l), l.raw)
				msgs = append(msgs, l.Msg)
			}
			queries := map[string]int{"bearer": 1, "basic": 2, "hmac": 2} // basic also looks up the password hash, hmac the key
			assert.Equal(t, queries[scheme], count(msgs, "sql"), "every query is logged, with the user: %v", msgs)
			assert.Contains(t, msgs, "http request", "the access log")
		})
	}
	t.Run("failed basic names no user", func(t *testing.T) {
		r := request(t, http.MethodGet, base+"/me", "", basicAuth(ada.ID, "wrong")...)
		assertUnauthenticated(t, r)

		var msgs []string
		for _, l := range requestLogs(t, s, r.Body.TraceID) {
			assert.Empty(t, userIDOf(t, l), "an unverified user is not logged as the user: %s", l.raw)
			msgs = append(msgs, l.Msg)
		}
		assert.Contains(t, msgs, "sql", "the password check's query is still logged")
	})
}

// userIDOf returns the user_id of the log line l.
func userIDOf(t *testing.T, l logLine) string {
	t.Helper()
	var f struct {
		UserID string `json:"user_id"`
	}
	require.NoError(t, json.Unmarshal([]byte(l.raw), &f))
	return f.UserID
}

func TestRequestCredentialsNeverReachTheLog(t *testing.T) {
	t.Parallel()
	s, _, base := startAuth(t)
	const marker = "SeCrEtMaRkEr0123456789" // a token sent without its scheme, or a scheme that is one
	basic := basicAuth(marker, marker)[1]   // a failed Basic login: neither the user nor the password is logged
	for _, value := range []string{marker, marker + " rest", "Bearer", basic} {
		r := request(t, http.MethodGet, base+"/me", "", "Authorization", value)
		assertUnauthenticated(t, r)
		requestLogs(t, s, r.Body.TraceID)
	}

	for _, l := range s.seen() {
		assert.NotContains(t, l.raw, marker)
	}
}

func TestPasswordsAreStoredOnlyAsHashes(t *testing.T) {
	t.Parallel()
	forEachDriver(t, func(t *testing.T, d *driver) {
		dsn := d.migratedDatabase(t)
		_, open := startHTTPOn(t, dsn, nil, d.args(dsn)...)
		_, base := startHTTPOn(t, dsn, nil, append(d.args(dsn), authArgs...)...)
		const password = "correct horse"
		ada := createUserWithPassword(t, open, "ada", password)

		stored := d.query(t, dsn, "SELECT password_hash FROM users WHERE id = "+ada.ID)

		assert.NotContains(t, stored, password)
		require.NoError(t, bcrypt.CompareHashAndPassword([]byte(stored), []byte(password)), "a bcrypt hash of the password")
		var me user
		testkit.AssertOK(t, request(t, http.MethodGet, base+"/me", "", bearer(login(t, base, ada.ID, password))...), &me)
		assert.Equal(t, ada, me)
		read := request(t, http.MethodGet, open+"/users/"+ada.ID, "")
		testkit.AssertOK(t, read, nil)
		assert.NotContains(t, read.Raw, "password", "a read of the user carries no hash")
	})
}

func TestJWTKeyIsASecretAndChecked(t *testing.T) {
	t.Parallel()
	t.Run("redacted when printed", func(t *testing.T) {
		got := printedConfig(t, nil, "--auth.jwt.key="+testJWTKey)

		assert.Equal(t, "******", got["auth.jwt.key"])
	})
	t.Run("too short", func(t *testing.T) {
		for _, command := range [][]string{{"serve", "--http.addr=127.0.0.1:0"}, {"config", "print"}} {
			r := run(t, nil, append(command, "--auth.jwt.key=short")...)

			assert.NotEqual(t, 0, r.code)
			assert.Contains(t, r.stderr, "auth.jwt.key: must be at least 32 bytes")
			assert.NotContains(t, r.stderr+r.stdout, "--auth.jwt.key=short", "the key is not echoed")
		}
	})
	t.Run("required once auth is enabled", func(t *testing.T) {
		for _, command := range [][]string{
			{"serve", "--http.addr=127.0.0.1:0", "--admin.addr=127.0.0.1:0", "--db.dsn=" + migratedDatabase(t)},
			{"config", "print"},
		} {
			r := run(t, nil, append(command, "--middleware.enabled=auth")...)

			assert.NotEqual(t, 0, r.code)
			assert.Contains(t, r.stderr, "invalid config: auth.jwt.key: must be set when middleware.enabled includes auth")
			assert.Empty(t, r.stdout, "rejected in the common validation, before logging starts and before the database is opened")
		}
	})
	t.Run("not needed without auth", func(t *testing.T) {
		_, base := startHTTP(t, nil)                            // no key, no auth middleware
		createUserWithPassword(t, base, "ada", "correct horse") // serving, unauthenticated
		assert.Equal(t, http.StatusNotFound, request(t, http.MethodPost, base+"/login", `{"user_id": "1", "password": "x"}`).Status, "no login without auth")
	})
	for _, tt := range []struct{ arg, want string }{
		{"--auth.jwt.ttl=0s", "auth.jwt.ttl"},
		{"--auth.jwt.refresh_window=-1s", "auth.jwt.refresh_window"},
		{"--auth.strategy=", "auth.strategy: must not be empty"},
		{"--auth.hmac.max_skew=0s", "auth.hmac.max_skew"},
	} {
		t.Run(tt.arg, func(t *testing.T) {
			r := run(t, nil, "config", "print", tt.arg)

			assert.NotEqual(t, 0, r.code)
			assert.Contains(t, r.stderr, tt.want)
		})
	}
}

// tamper changes the first character of tok's signature, all of whose bits count.
func tamper(tok string) string {
	i := strings.LastIndex(tok, ".") + 1
	c := byte('A')
	if tok[i] == 'A' {
		c = 'B'
	}
	return tok[:i] + string(c) + tok[i+1:]
}

// count returns how many of ss are s.
func count(ss []string, s string) int {
	n := 0
	for _, x := range ss {
		if x == s {
			n++
		}
	}
	return n
}

func TestAuthCoexistsWithTheWorkerAndTheScheduler(t *testing.T) {
	t.Parallel()
	t.Run("every role needs the key once auth is enabled", func(t *testing.T) {
		for _, command := range [][]string{
			{"worker", "--redis.addr=127.0.0.1:1"},
			{"cron", "--redis.addr=127.0.0.1:1", "--db.dsn=u:p@tcp(127.0.0.1:1)/none"},
			{"serve", "--with_worker", "--with_cron", "--redis.addr=127.0.0.1:1", "--db.dsn=u:p@tcp(127.0.0.1:1)/none"},
		} {
			r := run(t, nil, append(command, "--middleware.enabled=auth")...)

			assert.NotEqual(t, 0, r.code, command)
			assert.Contains(t, r.stderr, "invalid config: auth.jwt.key: must be set when middleware.enabled includes auth", command)
			assert.Empty(t, r.stdout, command)
		}
	})
	t.Run("serve runs them with auth on", func(t *testing.T) {
		srv := testkit.StartRedis(t.Context(), t)
		dsn := migratedDatabase(t)
		_, open := startHTTPOn(t, dsn, nil)
		ada := createUserWithPassword(t, open, "ada", "correct horse")
		args := append(slices.Clone(authArgs), "--redis.addr="+srv.Addr(), "--with_worker", "--with_cron", "--config", everySecond(t, "cleanup_expired_secrets"))
		s, base := startHTTPOn(t, dsn, nil, args...)

		assertUnauthenticated(t, request(t, http.MethodPost, base+"/users/"+ada.ID+"/welcome", ""))
		tok := login(t, base, ada.ID, "correct horse")
		testkit.AssertOK(t, request(t, http.MethodPost, base+"/users/"+ada.ID+"/welcome", "", bearer(tok)...), nil)

		assert.Equal(t, ada.ID, taskLog(t, s.waitFor(t, "welcome message sent", "")).User)
		assert.Equal(t, "ok", s.waitJob(t, "cron job finished", "cleanup_expired_secrets").String("result"))
	})
	t.Run("the worker and cron subcommands start with auth on", func(t *testing.T) {
		srv := testkit.StartRedis(t.Context(), t)
		startWorker(t, srv, nil, authArgs...)
		c := startCron(t, srv.Addr(), nil, append(slices.Clone(authArgs), "--config", everySecond(t, "cleanup_expired_secrets"))...)
		assert.Equal(t, "ok", c.waitJob(t, "cron job finished", "cleanup_expired_secrets").String("result"))
	})
}
