package middleware

import (
	"context"
	"net/http"
	"slices"

	"github.com/gin-gonic/gin"
)

// Authenticator authenticates a request: it returns ctx carrying the
// caller's identity, or an error for the failure response, such as
// errx.ErrUnauthenticated. auth.Authenticate with a strategy is one.
type Authenticator func(ctx context.Context, r *http.Request) (context.Context, error)

// Auth lets through only requests authenticate accepts, with the request
// context it returns, so every layer below sees the identity; any other is
// answered by fail with authenticate's error. Requests for the route
// templates in public (as gin's FullPath, such as "/login") pass without
// authentication; an unmatched route is not public.
func Auth(authenticate Authenticator, public []string, fail FailFunc) gin.HandlerFunc {
	return func(c *gin.Context) {
		if route := c.FullPath(); route != "" && slices.Contains(public, route) {
			c.Next()
			return
		}
		ctx, err := authenticate(c.Request.Context(), c.Request)
		if err != nil {
			fail(c, err)
			return
		}
		c.Request = c.Request.WithContext(ctx)
		c.Next()
	}
}
