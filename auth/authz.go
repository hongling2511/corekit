package auth

import (
	"context"

	"github.com/hongling2511/corekit/errx"
)

// Authorizer decides whether a subject may perform an action on an object.
// Business code depends on it alone, never on the policy engine behind it;
// Casbin is the default one.
type Authorizer interface {
	// Allow reports whether subject may perform action on object. An error
	// means it cannot tell, not that the answer is no.
	Allow(ctx context.Context, subject, object, action string) (bool, error)
}

// Authorize checks that the identity ctx carries (see IdentityFrom) may
// perform action on object, by a. A context without an identity is
// errx.ErrUnauthenticated; an identity a does not allow is
// errx.ErrPermissionDenied; an error of a goes up as is.
func Authorize(ctx context.Context, a Authorizer, object, action string) error {
	id, ok := IdentityFrom(ctx)
	if !ok {
		return errx.ErrUnauthenticated.Wrap(nil, "no identity to authorize")
	}
	allowed, err := a.Allow(ctx, id.UserID, object, action)
	if err != nil {
		return err
	}
	if !allowed {
		return errx.ErrPermissionDenied.Wrap(nil, "user "+id.UserID+" may not "+action+" "+object)
	}
	return nil
}
