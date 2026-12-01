package auth_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/hongling2511/corekit/auth"
	"github.com/hongling2511/corekit/errx"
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
