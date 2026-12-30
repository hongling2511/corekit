package httpx_test

import (
	"math"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/hongling2511/corekit/errx"
	"github.com/hongling2511/corekit/httpx"
)

func bindPage(query string) (httpx.Page, error) {
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodGet, "/?"+query, nil)
	return httpx.BindPage(c)
}

func TestBindPageReadsThePageAndItsSize(t *testing.T) {
	for query, want := range map[string]struct{ limit, offset int }{
		"":                                     {20, 0},
		"page=3":                               {20, 40},
		"page_size=100":                        {100, 0},
		"page=2&page_size=1":                   {1, 1},
		"page=9223372036854775807":             {20, math.MaxInt},
		"page=9223372036854775807&page_size=1": {1, math.MaxInt - 1},
	} {
		p, err := bindPage(query)

		require.NoError(t, err, query)
		assert.Equal(t, want.limit, p.Limit(), query)
		assert.Equal(t, want.offset, p.Offset(), query)
	}
}

func TestBindPageRefusesWhatIsNoPage(t *testing.T) {
	for _, query := range []string{
		"page=0", "page=-1", "page=x", "page=1.5", "page=", "page=9223372036854775808",
		"page_size=0", "page_size=-1", "page_size=101", "page_size=x", "page_size=",
	} {
		_, err := bindPage(query)

		assert.ErrorIs(t, err, errx.ErrBind, query)
	}
}
