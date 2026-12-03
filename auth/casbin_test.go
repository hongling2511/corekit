package auth_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/hongling2511/corekit/auth"
)

// allowed reports a's decision, failing the test on an error.
func allowed(t *testing.T, a auth.Authorizer, subject, object, action string) bool {
	t.Helper()
	ok, err := a.Allow(context.Background(), subject, object, action)
	require.NoError(t, err)
	return ok
}

func TestCasbinKeepsItsOwnCopyOfTheLoadedRules(t *testing.T) {
	ctx := context.Background()
	c, err := auth.NewCasbin(ctx, auth.NewAuthzOptions())
	require.NoError(t, err)
	perm := []string{"reader", "/users", "GET"}
	grant := []string{"1", "reader"}
	require.NoError(t, c.Load(ctx, []auth.Rule{{Type: "p", Values: perm}, {Type: "g", Values: grant}}))
	require.True(t, allowed(t, c, "1", "/users", "GET"))

	// The caller reuses its buffers.
	copy(perm, []string{"writer", "/secrets", "DELETE"})
	copy(grant, []string{"2", "writer"})

	assert.True(t, allowed(t, c, "1", "/users", "GET"))
	assert.False(t, allowed(t, c, "2", "/secrets", "DELETE"))
}

func TestCasbinCheckValidatesRulesWithoutPublishingThem(t *testing.T) {
	ctx := context.Background()
	c, err := auth.NewCasbin(ctx, auth.NewAuthzOptions())
	require.NoError(t, err)
	rules := []auth.Rule{{Type: "p", Values: []string{"reader", "/users", "GET"}}, {Type: "g", Values: []string{"1", "reader"}}}

	require.NoError(t, c.Check(ctx, rules))
	assert.False(t, allowed(t, c, "1", "/users", "GET"), "checked, not loaded")
	assert.Error(t, c.Check(ctx, []auth.Rule{{Type: "p", Values: []string{"reader", "/users"}}}), "too few values")
	assert.Error(t, c.Check(ctx, []auth.Rule{{Type: "x", Values: []string{"a"}}}), "unknown type")
}
