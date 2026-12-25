package main

import "context"

// authzRuleStore keeps the authorization rules.
type authzRuleStore interface {
	// All returns every rule in creation order: what authorization
	// evaluates, which one page would cut short.
	All(ctx context.Context) ([]AuthzRule, error)
	// List returns up to limit rules in creation order, after the first
	// offset, and how many there are in all.
	List(ctx context.Context, limit, offset int) (rules []AuthzRule, total int, err error)
	Create(ctx context.Context, r AuthzRule) (AuthzRule, error)
	// Delete deletes the rule id names; one that does not exist is
	// ErrAuthzRuleNotFound.
	Delete(ctx context.Context, id string) error
}
