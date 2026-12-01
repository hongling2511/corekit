package auth_test

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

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
