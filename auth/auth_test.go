package auth_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/hongling2511/corekit/auth"
	"github.com/hongling2511/corekit/errx"
	"github.com/hongling2511/corekit/log"
)

// apiKey is a program's own strategy: strategies take a plain
// *http.Request, so any can be written and composed without gin.
type apiKey struct{}

func (apiKey) Authenticate(_ context.Context, r *http.Request) (auth.Identity, error) {
	if r.Header.Get("Authorization") == "ApiKey k1" {
		return auth.Identity{UserID: "svc"}, nil
	}
	return auth.Identity{}, errx.ErrUnauthenticated
}

func TestAutoComposesStrategiesByScheme(t *testing.T) {
	basic := auth.NewBasic(func(_ context.Context, user, password string) (auth.Identity, error) {
		if user == "ada" && password == "pw" {
			return auth.Identity{UserID: "1"}, nil
		}
		return auth.Identity{}, errx.ErrUnauthenticated
	})
	s := auth.NewAuto(map[string]auth.Strategy{"Basic": basic, "ApiKey": apiKey{}})

	for header, want := range map[string]string{"ApiKey k1": "svc", "ApiKey k2": "", "": "", "Bearer x": ""} {
		r := httptest.NewRequest(http.MethodGet, "/", nil)
		r.Header.Set("Authorization", header)
		ctx, err := auth.Authenticate(context.Background(), r, s)
		if want == "" {
			assert.ErrorIs(t, err, errx.ErrUnauthenticated, header)
			continue
		}
		require.NoError(t, err, header)
		id, ok := auth.IdentityFrom(ctx)
		assert.True(t, ok)
		assert.Equal(t, want, id.UserID)
	}

	r := httptest.NewRequest(http.MethodGet, "/", nil)
	r.SetBasicAuth("ada", "pw")
	ctx, err := auth.Authenticate(context.Background(), r, s)
	require.NoError(t, err)
	id, _ := auth.IdentityFrom(ctx)
	assert.Equal(t, "1", id.UserID)
}

// loggingStrategy logs with both contexts a strategy has, then accepts the
// request when it carries the right key.
type loggingStrategy struct{}

func (loggingStrategy) Authenticate(ctx context.Context, r *http.Request) (auth.Identity, error) {
	slog.InfoContext(ctx, "lookup", "via", "ctx")
	slog.InfoContext(r.Context(), "lookup", "via", "request")
	if r.Header.Get("Authorization") == "Key ok" {
		return auth.Identity{UserID: "u-1"}, nil
	}
	return auth.Identity{}, errx.ErrUnauthenticated
}

func TestWhatAStrategyLogsCarriesTheIdentityOnlyOnceVerified(t *testing.T) {
	var buf bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(log.NewContextHandler(slog.NewJSONHandler(&buf, nil))))
	t.Cleanup(func() { slog.SetDefault(prev) })

	for header, wantUser := range map[string]string{"Key ok": "u-1", "Key no": ""} {
		buf.Reset()
		r := httptest.NewRequest(http.MethodGet, "/", nil)
		r.Header.Set("Authorization", header)

		_, _ = auth.Authenticate(r.Context(), r, loggingStrategy{})

		var vias []string
		for _, line := range strings.Split(strings.TrimSpace(buf.String()), "\n") {
			var rec struct {
				Via    string `json:"via"`
				UserID string `json:"user_id"`
			}
			require.NoError(t, json.Unmarshal([]byte(line), &rec), line)
			assert.Equal(t, wantUser, rec.UserID, "%s: %s", header, line)
			vias = append(vias, rec.Via)
		}
		assert.ElementsMatch(t, []string{"ctx", "request"}, vias, header)
	}
}

func TestRefreshReconfirmsTheUsersCredentials(t *testing.T) {
	j, err := auth.NewJWT(&auth.JWTOptions{Key: strings.Repeat("k", 32), TTL: time.Hour, RefreshWindow: time.Hour})
	require.NoError(t, err)
	ctx := context.Background()
	const stamp = "$2a$10$the-password-hash-at-login"
	tok, err := j.Issue(ctx, auth.Identity{UserID: "u-1"}, stamp)
	require.NoError(t, err)
	assert.NotContains(t, tok.Value, "the-password-hash", "the token carries only a keyed digest")
	assert.NotContains(t, decodeJWTPayload(t, tok.Value), "the-password-hash")
	stampIs := func(s string, err error) auth.CredentialStamp {
		return func(_ context.Context, userID string) (string, error) {
			assert.Equal(t, "u-1", userID)
			return s, err
		}
	}

	t.Run("unchanged", func(t *testing.T) {
		next, err := j.Refresh(ctx, tok.Value, stampIs(stamp, nil))
		require.NoError(t, err)
		_, err = j.Refresh(ctx, next.Value, stampIs(stamp, nil))
		assert.NoError(t, err, "the refreshed token carries the stamp on")
	})
	t.Run("changed", func(t *testing.T) {
		_, err := j.Refresh(ctx, tok.Value, stampIs("$2a$10$a-new-password-hash", nil))
		assert.ErrorIs(t, err, errx.ErrUnauthenticated)
	})
	t.Run("user gone", func(t *testing.T) {
		_, err := j.Refresh(ctx, tok.Value, stampIs("", errx.ErrUnauthenticated.Wrap(nil, "no such user")))
		assert.ErrorIs(t, err, errx.ErrUnauthenticated)
	})
	t.Run("cannot tell", func(t *testing.T) {
		down := errors.New("database down")
		_, err := j.Refresh(ctx, tok.Value, stampIs("", down))
		assert.ErrorIs(t, err, down)
		assert.NotErrorIs(t, err, errx.ErrUnauthenticated)
	})
}

// decodeJWTPayload returns the decoded claims part of tok.
func decodeJWTPayload(t *testing.T, tok string) string {
	t.Helper()
	parts := strings.Split(tok, ".")
	require.Len(t, parts, 3)
	b, err := base64.RawURLEncoding.DecodeString(parts[1])
	require.NoError(t, err)
	return string(b)
}

// TestHMACAcceptsTheREADMEExample checks the worked example of "Signing
// requests with an API key" in the README.
func TestHMACAcceptsTheREADMEExample(t *testing.T) {
	const secret = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	lookup := func(_ context.Context, keyID string) (auth.APIKey, error) {
		if keyID != "7" {
			return auth.APIKey{}, errx.ErrUnauthenticated
		}
		return auth.APIKey{UserID: "1", Secret: []byte(secret)}, nil
	}
	// The example's timestamp is long past: a window wide enough to accept it.
	s, err := auth.NewHMAC(&auth.HMACOptions{MaxSkew: math.MaxInt64}, lookup)
	require.NoError(t, err)
	const body = `{"user_id": "1", "name": "deploy"}`
	r := httptest.NewRequest(http.MethodPost, "/secrets?dry_run=true", strings.NewReader(body))
	r.Header.Set("Authorization", "HMAC-SHA256 KeyID=7, Timestamp=1767225600, Signature=6e0492c73a10ead3047b994e14bbf1c30568c77235b14a51c8be67b16e413d19")

	ctx, err := auth.Authenticate(context.Background(), r, s)

	require.NoError(t, err)
	id, _ := auth.IdentityFrom(ctx)
	assert.Equal(t, "1", id.UserID)
	read, err := io.ReadAll(r.Body)
	require.NoError(t, err)
	assert.Equal(t, body, string(read), "the body is left to be read again")
}
