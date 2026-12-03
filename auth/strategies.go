package auth

import (
	"context"
	"net/http"
	"strings"

	"github.com/hongling2511/corekit/errx"
)

// PasswordChecker returns the identity of the user with username and
// password, errx.ErrUnauthenticated when they do not match, or another
// error when it cannot tell.
type PasswordChecker func(ctx context.Context, username, password string) (Identity, error)

// NewBasic returns the strategy of HTTP Basic authentication
// (Authorization: Basic base64(username:password)), checked by check.
func NewBasic(check PasswordChecker) Strategy { return basic{check: check} }

type basic struct{ check PasswordChecker }

func (b basic) Authenticate(ctx context.Context, r *http.Request) (Identity, error) {
	username, password, ok := r.BasicAuth()
	if !ok {
		return Identity{}, errx.ErrUnauthenticated.Wrap(nil, "no basic credentials")
	}
	return b.check(ctx, username, password)
}

// NewAuto returns a strategy that hands each request to the strategy of its
// Authorization scheme (such as "Basic" or "Bearer"; matched in any case).
// A request without the header, or with a scheme byScheme lacks, is
// errx.ErrUnauthenticated. Its errors never carry the request's values.
func NewAuto(byScheme map[string]Strategy) Strategy {
	a := auto{}
	for scheme, s := range byScheme {
		a[strings.ToLower(scheme)] = s
	}
	return a
}

type auto map[string]Strategy

func (a auto) Authenticate(ctx context.Context, r *http.Request) (Identity, error) {
	scheme, _, _ := strings.Cut(r.Header.Get("Authorization"), " ")
	if scheme == "" {
		return Identity{}, errx.ErrUnauthenticated.Wrap(nil, "no Authorization header")
	}
	s, ok := a[strings.ToLower(scheme)]
	if !ok {
		// Not the scheme itself: a token sent without one would reach the log.
		return Identity{}, errx.ErrUnauthenticated.Wrap(nil, "unsupported Authorization scheme")
	}
	return s.Authenticate(ctx, r)
}

// bearerToken returns the token of an Authorization: Bearer header.
func bearerToken(r *http.Request) (string, bool) {
	scheme, tok, ok := strings.Cut(r.Header.Get("Authorization"), " ")
	tok = strings.TrimSpace(tok)
	return tok, ok && strings.EqualFold(scheme, "Bearer") && tok != ""
}
