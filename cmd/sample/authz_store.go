package main

import "context"

// authzRuleStore keeps the authorization rules.
type authzRuleStore interface {
	List(ctx context.Context) ([]AuthzRule, error)
	Create(ctx context.Context, r AuthzRule) (AuthzRule, error)
	// Delete deletes the rule id names; one that does not exist is
	// ErrAuthzRuleNotFound.
	Delete(ctx context.Context, id string) error
}
