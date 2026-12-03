package main

import (
	"context"
	"fmt"
	"sync"

	"github.com/hongling2511/corekit/auth"
	"github.com/hongling2511/corekit/errx"
)

// AuthzRule is an authorization rule: a policy line of the model, such as
// a permission (type p: role, object, action) or a role grant (type g:
// user ID, role) in the built-in RBAC model.
type AuthzRule struct {
	ID     string   `json:"id"`
	Type   string   `json:"type"`
	Values []string `json:"values"`
}

// ruleLoader replaces the rules authorization evaluates: at once (Load),
// or prepared first and put in force later by publish, which cannot fail
// (Prepare); auth.Casbin is one.
type ruleLoader interface {
	Load(ctx context.Context, rules []auth.Rule) error
	Prepare(ctx context.Context, rules []auth.Rule) (publish func(), err error)
}

// authzService manages the authorization rules: they live in the store and
// in memory, in the loader, which it brings up to date on every change.
// Only this process's memory: other instances load the rules when they
// start.
type authzService struct {
	mu     sync.Mutex // held through a change and its load, so the last load is of the last change
	tx     transactor
	store  authzRuleStore
	loader ruleLoader
}

func newAuthzService(tx transactor, store authzRuleStore, loader ruleLoader) *authzService {
	return &authzService{tx: tx, store: store, loader: loader}
}

// Load loads the stored rules into memory.
func (s *authzService) Load(ctx context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	rules, err := s.stored(ctx)
	if err != nil {
		return err
	}
	if err := s.loader.Load(ctx, rules); err != nil {
		return fmt.Errorf("load authorization rules: %w", err)
	}
	return nil
}

// stored returns the rules the store holds.
func (s *authzService) stored(ctx context.Context) ([]auth.Rule, error) {
	rules, err := s.store.List(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]auth.Rule, len(rules))
	for i, r := range rules {
		out[i] = auth.Rule{Type: r.Type, Values: r.Values}
	}
	return out, nil
}

func (s *authzService) List(ctx context.Context) ([]AuthzRule, error) {
	return s.store.List(ctx)
}

// Add stores r and loads it; a rule the model does not take is
// errx.ErrBind, and is not stored.
func (s *authzService) Add(ctx context.Context, r AuthzRule) (AuthzRule, error) {
	var added AuthzRule
	err := s.change(ctx, func(ctx context.Context) (err error) {
		added, err = s.store.Create(ctx, r)
		return err
	})
	return added, err
}

// Delete deletes the rule id names and loads the rest; a rule that does
// not exist is ErrAuthzRuleNotFound.
func (s *authzService) Delete(ctx context.Context, id string) error {
	return s.change(ctx, func(ctx context.Context) error { return s.store.Delete(ctx, id) })
}

// change makes the change f in a transaction, which commits only when the
// rules as they are then build into a snapshot (else errx.ErrBind), and
// puts that snapshot in force once it has committed: no request is decided
// by rules that are not committed, and the database and memory agree.
func (s *authzService) change(ctx context.Context, f func(ctx context.Context) error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	var publish func()
	err := s.tx.Transaction(ctx, func(ctx context.Context) error {
		if err := f(ctx); err != nil {
			return err
		}
		rules, err := s.stored(ctx)
		if err != nil {
			return err
		}
		if publish, err = s.loader.Prepare(ctx, rules); err != nil {
			return errx.ErrBind.Wrap(err, "prepare authorization rules")
		}
		return nil
	})
	if err != nil {
		return err // the snapshot, if any, is dropped
	}
	publish()
	return nil
}
