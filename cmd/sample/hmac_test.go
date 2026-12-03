package main_test

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/hongling2511/corekit/testkit"
)

// apiKey is a secret as POST /secrets answers it: with its key, shown once.
type apiKey struct {
	ID     string `json:"id"`
	UserID string `json:"user_id"`
	Key    string `json:"key"`
}

// createAPIKey creates a secret for the user with userID and returns it with its key.
func createAPIKey(t *testing.T, base, userID string) apiKey {
	t.Helper()
	var k apiKey
	require.True(t, testkit.AssertOK(t, request(t, http.MethodPost, base+"/secrets", `{"user_id": "`+userID+`", "name": "ci"}`), &k))
	require.NotEmpty(t, k.Key, "POST /secrets answers the new secret's key")
	return k
}

// hmacAuth returns the Authorization header that signs method rawURL with
// body, with the key k at ts, computed as the README's "Signing requests
// with an API key" says, not with the library's code.
func hmacAuth(t *testing.T, k apiKey, method, rawURL, body string, ts time.Time) []string {
	t.Helper()
	u, err := url.Parse(rawURL)
	require.NoError(t, err)
	bodyHash := sha256.Sum256([]byte(body))
	stamp := strconv.FormatInt(ts.Unix(), 10)
	toSign := strings.Join([]string{"HMAC-SHA256", method, u.EscapedPath(), u.RawQuery, stamp, hex.EncodeToString(bodyHash[:])}, "\n")
	m := hmac.New(sha256.New, []byte(k.Key))
	m.Write([]byte(toSign))
	return []string{"Authorization", "HMAC-SHA256 KeyID=" + k.ID + ", Timestamp=" + stamp + ", Signature=" + hex.EncodeToString(m.Sum(nil))}
}

func TestARequestSignedWithAnAPIKeyActsAsTheKeysUser(t *testing.T) {
	t.Parallel()
	_, open, base := startAuth(t)
	ada := createUserWithPassword(t, open, "ada", "correct horse")
	createUserWithPassword(t, open, "bob", "battery staple")
	k := createAPIKey(t, open, ada.ID)

	var me user
	testkit.AssertOK(t, request(t, http.MethodGet, base+"/me", "", hmacAuth(t, k, http.MethodGet, base+"/me", "", time.Now())...), &me)

	assert.Equal(t, ada, me)
}

func TestSignedRequestsThatDoNotCheckOutAreUnauthenticated(t *testing.T) {
	t.Parallel()
	_, open, base := startAuth(t)
	ada := createUserWithPassword(t, open, "ada", "correct horse")
	k := createAPIKey(t, open, ada.ID)
	wrongKey := k
	wrongKey.Key = strings.Repeat("0", 64)
	unknown := k
	unknown.ID = "424242"
	now := time.Now()
	me := base + "/me"

	for name, header := range map[string][]string{
		"wrong signature":           hmacAuth(t, wrongKey, http.MethodGet, me, "", now),
		"unknown key":               hmacAuth(t, unknown, http.MethodGet, me, "", now),
		"timestamp too old":         hmacAuth(t, k, http.MethodGet, me, "", now.Add(-6*time.Minute)),
		"timestamp too far ahead":   hmacAuth(t, k, http.MethodGet, me, "", now.Add(6*time.Minute)),
		"signed for another method": hmacAuth(t, k, http.MethodPost, me, "", now),
		"signed for another path":   hmacAuth(t, k, http.MethodGet, base+"/users", "", now),
		"signed for another query":  hmacAuth(t, k, http.MethodGet, me+"?a=1", "", now),
		"signed for another body":   hmacAuth(t, k, http.MethodGet, me, "{}", now),
		"no signature":              {"Authorization", "HMAC-SHA256 KeyID=" + k.ID + ", Timestamp=1"},
		"signature not hex":         {"Authorization", "HMAC-SHA256 KeyID=" + k.ID + ", Timestamp=" + strconv.FormatInt(now.Unix(), 10) + ", Signature=zz"},
	} {
		t.Run(name, func(t *testing.T) {
			assertUnauthenticated(t, request(t, http.MethodGet, me, "", header...))
		})
	}
	t.Run("the body, path and query are covered as sent", func(t *testing.T) {
		b := `{"user_id": "` + ada.ID + `", "name": "deploy"}`
		testkit.AssertOK(t, request(t, http.MethodPost, base+"/secrets?x=1", b, hmacAuth(t, k, http.MethodPost, base+"/secrets?x=1", b, now)...), nil)
		assertUnauthenticated(t, request(t, http.MethodPost, base+"/secrets?x=1", b, hmacAuth(t, k, http.MethodPost, base+"/secrets?x=1", b+" ", now)...))
		assertUnauthenticated(t, request(t, http.MethodPost, base+"/secrets?x=2", b, hmacAuth(t, k, http.MethodPost, base+"/secrets?x=1", b, now)...))
	})
}

func TestAPIKeysAndSignaturesNeverReachTheLog(t *testing.T) {
	t.Parallel()
	dsn := migratedDatabase(t)
	creator, open := startHTTPOn(t, dsn, nil, "--log.level=debug") // debug: the INSERT is logged too
	s, base := startHTTPOn(t, dsn, nil, append(slices.Clone(authArgs), "--log.level=debug")...)
	ada := createUserWithPassword(t, open, "ada", "correct horse")
	k := createAPIKey(t, open, ada.ID)
	ok := hmacAuth(t, k, http.MethodGet, base+"/me", "", time.Now())
	bad := hmacAuth(t, k, http.MethodGet, base+"/users", "", time.Now())

	testkit.AssertOK(t, request(t, http.MethodGet, base+"/me", "", ok...), nil)
	r := request(t, http.MethodGet, base+"/me", "", bad...)
	assertUnauthenticated(t, r)
	requestLogs(t, s, r.Body.TraceID)

	_, okSig, _ := strings.Cut(ok[1], "Signature=")
	_, badSig, _ := strings.Cut(bad[1], "Signature=")
	for _, l := range append(creator.seen(), s.seen()...) {
		for _, secret := range []string{k.Key, okSig, badSig} {
			assert.NotContains(t, l.raw, secret)
		}
	}
	assert.NotContains(t, request(t, http.MethodGet, open+"/secrets", "").Raw, k.Key, "the key is shown only at creation")
	assert.NotContains(t, request(t, http.MethodGet, open+"/secrets/"+k.ID, "").Raw, k.Key)
}

func TestTheSignedTimestampWindowIsConfigurable(t *testing.T) {
	t.Parallel()
	_, open, base := startAuth(t, "--auth.hmac.max_skew=1m")
	ada := createUserWithPassword(t, open, "ada", "correct horse")
	k := createAPIKey(t, open, ada.ID)
	me := base + "/me"

	testkit.AssertOK(t, request(t, http.MethodGet, me, "", hmacAuth(t, k, http.MethodGet, me, "", time.Now().Add(-30*time.Second))...), nil)
	assertUnauthenticated(t, request(t, http.MethodGet, me, "", hmacAuth(t, k, http.MethodGet, me, "", time.Now().Add(-2*time.Minute))...))
}

func TestASignedBodyOver1MiBIsUnauthenticated(t *testing.T) {
	t.Parallel()
	_, open, base := startAuth(t)
	ada := createUserWithPassword(t, open, "ada", "correct horse")
	k := createAPIKey(t, open, ada.ID)
	b := `{"user_id": "` + ada.ID + `", "name": "deploy", "pad": "` + strings.Repeat("x", 1<<20) + `"}`

	assertUnauthenticated(t, request(t, http.MethodPost, base+"/secrets", b, hmacAuth(t, k, http.MethodPost, base+"/secrets", b, time.Now())...))
}

func TestAnAuthenticatedUserIssuesKeysOnlyForThemselves(t *testing.T) {
	t.Parallel()
	_, open, base, dsn := startAuthOn(t)
	ada := createUserWithPassword(t, open, "ada", "correct horse")
	bob := createUserWithPassword(t, open, "bob", "battery staple")
	adaKey := createAPIKey(t, open, ada.ID)
	before := mysqlDriver.query(t, dsn, "SELECT COUNT(*) FROM secrets")

	for name, header := range map[string][]string{
		"bearer": bearer(login(t, base, ada.ID, "correct horse")),
		"basic":  basicAuth(ada.ID, "correct horse"),
	} {
		t.Run(name, func(t *testing.T) {
			r := request(t, http.MethodPost, base+"/secrets", `{"user_id": "`+bob.ID+`", "name": "stolen"}`, header...)

			testkit.AssertFail(t, r, http.StatusForbidden, 100004, "permission denied")
		})
	}
	t.Run("hmac", func(t *testing.T) {
		b := `{"user_id": "` + bob.ID + `", "name": "stolen"}`
		r := request(t, http.MethodPost, base+"/secrets", b, hmacAuth(t, adaKey, http.MethodPost, base+"/secrets", b, time.Now())...)

		testkit.AssertFail(t, r, http.StatusForbidden, 100004, "permission denied")
	})
	assert.Equal(t, before, mysqlDriver.query(t, dsn, "SELECT COUNT(*) FROM secrets"), "nothing is persisted")
	assert.Equal(t, "0", mysqlDriver.query(t, dsn, "SELECT COUNT(*) FROM secrets WHERE name = 'stolen'"))

	t.Run("for themselves", func(t *testing.T) {
		var own apiKey
		testkit.AssertOK(t, request(t, http.MethodPost, base+"/secrets", `{"user_id": "`+ada.ID+`", "name": "mine"}`, basicAuth(ada.ID, "correct horse")...), &own)

		assert.Equal(t, ada.ID, own.UserID)
		assert.NotEmpty(t, own.Key)
	})
}

func TestAmbiguousSignedHeadersAreUnauthenticated(t *testing.T) {
	t.Parallel()
	_, open, base := startAuth(t)
	ada := createUserWithPassword(t, open, "ada", "correct horse")
	k := createAPIKey(t, open, ada.ID)
	me := base + "/me"
	valid := hmacAuth(t, k, http.MethodGet, me, "", time.Now())[1]

	t.Run("a field given twice", func(t *testing.T) {
		assertUnauthenticated(t, request(t, http.MethodGet, me, "", "Authorization", valid+", KeyID="+k.ID))
	})
	t.Run("two Authorization headers", func(t *testing.T) {
		req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, me, nil)
		require.NoError(t, err)
		req.Header.Add("Authorization", valid)
		req.Header.Add("Authorization", valid)
		resp, err := http.DefaultClient.Do(req)
		require.NoError(t, err)
		_ = resp.Body.Close()

		assert.Equal(t, http.StatusUnauthorized, resp.StatusCode)
	})
}

func TestDeletedAndExpiredKeysCannotSign(t *testing.T) {
	t.Parallel()
	forEachDriver(t, func(t *testing.T, d *driver) {
		dsn := d.migratedDatabase(t)
		_, open := startHTTPOn(t, dsn, nil, d.args(dsn)...)
		_, base := startHTTPOn(t, dsn, nil, append(d.args(dsn), authArgs...)...)
		ada := createUserWithPassword(t, open, "ada", "correct horse")
		live := createAPIKey(t, open, ada.ID)
		deleted := createAPIKey(t, open, ada.ID)
		testkit.AssertOK(t, request(t, http.MethodDelete, open+"/secrets/"+deleted.ID, ""), nil)
		expired := createAPIKey(t, open, ada.ID)
		d.exec(t, dsn, "UPDATE secrets SET expires_at = '2000-01-01 00:00:00' WHERE id = "+expired.ID)
		me := base + "/me"

		testkit.AssertOK(t, request(t, http.MethodGet, me, "", hmacAuth(t, live, http.MethodGet, me, "", time.Now())...), nil)
		assertUnauthenticated(t, request(t, http.MethodGet, me, "", hmacAuth(t, deleted, http.MethodGet, me, "", time.Now())...))
		assertUnauthenticated(t, request(t, http.MethodGet, me, "", hmacAuth(t, expired, http.MethodGet, me, "", time.Now())...))
	})
}
