package sdk_test

import (
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/hongling2511/corekit/cmd/sample/sdk"
)

// What is not the API, such as a proxy's page, is an error, never a
// success without data.
func TestAnswersThatAreNotTheAPIsAreErrors(t *testing.T) {
	t.Parallel()
	for name, answer := range map[string]struct {
		status            int
		contentType, body string
	}{
		"page":             {200, "text/html", "<html>"},
		"bad gateway":      {502, "text/html", "<html>"},
		"other JSON":       {200, "application/json", `{"ok": true}`},
		"not declared":     {200, "text/plain", `{"code": 0, "message": "OK", "data": {"id": "1", "name": "a"}}`},
		"truncated":        {200, "application/json", `{"code": 0, "mess`},
		"code 0 on a 500":  {500, "application/json", `{"code": 0}`},
		"a failure as 200": {200, "application/json", `{"code": 110001}`},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", answer.contentType)
				w.WriteHeader(answer.status)
				_, _ = io.WriteString(w, answer.body)
			}))
			defer s.Close()
			c, err := sdk.New(s.URL)
			require.NoError(t, err)

			_, err = c.GetUserWithResponse(t.Context(), "1")

			require.ErrorContains(t, err, "not the API's")
			var e *sdk.Error
			assert.NotErrorAs(t, err, &e)
		})
	}
}
