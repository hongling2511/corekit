// Package auth is corekit's authentication: pluggable strategies that tell
// who sent an HTTP request, and the identity they put in the context for
// every layer below.
//
// A Strategy takes a context and an *http.Request and returns an Identity
// or an error; it knows nothing of gin, so HTTP middleware and gRPC
// interceptors can share it. The built-ins are Basic, JWT, HMAC (requests
// signed with an API key) and Auto, which picks one of several strategies
// by the request's Authorization scheme.
// Strategies are registered by name on a Registry and the configuration
// (auth.strategy) chooses one.
package auth

import (
	"context"
	"net/http"

	"github.com/hongling2511/corekit/errx"
	"github.com/hongling2511/corekit/log"
)

// Identity is who a request comes from.
type Identity struct {
	UserID string // the authenticated user's ID
}

// Strategy authenticates requests.
type Strategy interface {
	// Authenticate returns the identity r proves, or an error: a request
	// without valid credentials is errx.ErrUnauthenticated, wrapping the
	// reason; any other error (a database failure, say) goes up as is.
	Authenticate(ctx context.Context, r *http.Request) (Identity, error)
}

type identityKey struct{}

// WithIdentity returns a copy of ctx carrying id, which IdentityFrom reads;
// every record logged with it carries id.UserID as user_id.
func WithIdentity(ctx context.Context, id Identity) context.Context {
	return log.WithUserID(context.WithValue(ctx, identityKey{}, id), id.UserID)
}

// IdentityFrom returns the identity ctx carries, if any.
func IdentityFrom(ctx context.Context) (Identity, bool) {
	id, ok := ctx.Value(identityKey{}).(Identity)
	return id, ok
}

// Authenticate authenticates r with s and returns ctx carrying the identity
// (see WithIdentity). What s logs while it works (a password lookup, say),
// with its context or the request's, is
// held until the outcome is known (see log.Hold): it then carries the
// identity when s accepts r, and no user when it does not, never a name
// the request merely claims. A strategy that reads the body (such as HMAC)
// leaves r.Body to be read again.
func Authenticate(ctx context.Context, r *http.Request, s Strategy) (context.Context, error) {
	held, release := log.Hold(ctx)
	out := ctx
	defer func() { release(out) }()
	// The request too: a strategy may log with r.Context().
	rr := r.WithContext(held)
	id, err := s.Authenticate(held, rr)
	r.Body = rr.Body // what a strategy that read the body put back
	if err != nil {
		return ctx, err
	}
	if id.UserID == "" {
		return ctx, errx.ErrUnauthenticated.Wrap(nil, "strategy returned no user ID")
	}
	out = WithIdentity(ctx, id)
	return out, nil
}
