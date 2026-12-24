package auth

import (
	"context"
	_ "embed" // the default model
	"fmt"
	"os"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/casbin/casbin/v3"
	"github.com/casbin/casbin/v3/model"
	"github.com/spf13/pflag"
)

// rbacModel is the default model: role-based access control.
//
//go:embed rbac_model.conf
var rbacModel string

// AuthzOptions is the authorization options block. Embed it in an options
// object under the key "authz"; its flags are --authz.model and
// --authz.reload_interval.
type AuthzOptions struct {
	// Model is the path of the casbin model file; empty for the built-in
	// role-based model (rbac_model.conf).
	Model string `mapstructure:"model"`
	// ReloadInterval is how often a Syncer reloads every rule, whether or
	// not it was told of a change: the longest a replica that missed a
	// notice keeps deciding by old rules while the store answers.
	ReloadInterval time.Duration `mapstructure:"reload_interval"`
}

// NewAuthzOptions returns the default options: the built-in RBAC model,
// reloaded every minute.
func NewAuthzOptions() *AuthzOptions { return &AuthzOptions{ReloadInterval: time.Minute} }

// AddFlags declares the block's flags on fs.
func (o *AuthzOptions) AddFlags(fs *pflag.FlagSet) {
	fs.StringVar(&o.Model, "authz.model", o.Model, "path of the casbin model file authorization evaluates; empty for the built-in role-based (RBAC) model")
	fs.DurationVar(&o.ReloadInterval, "authz.reload_interval", o.ReloadInterval, "how often every authorization rule is reloaded even without notice of a change, such as 1m")
}

// Complete does nothing; the block has no derived fields.
func (o *AuthzOptions) Complete() error { return nil }

// Validate reports a reload interval that is not positive. NewCasbin reads
// and checks the model file.
func (o *AuthzOptions) Validate() error {
	if o.ReloadInterval <= 0 {
		return fmt.Errorf("authz.reload_interval: invalid value %s, want a positive duration", o.ReloadInterval)
	}
	return nil
}

// Rule is one line of a casbin policy: its type, as the model names it
// ("p" for a permission, "g" for a role grant in the built-in model), and
// its values, such as admin, /users/:id, DELETE.
type Rule struct {
	Type   string
	Values []string
}

// Casbin is the Authorizer that evaluates a casbin model over rules held
// in memory. Load replaces the rules; it and Allow are safe to call
// concurrently, and every Allow that starts after Load returns sees the new
// rules. It keeps no rules anywhere else: whoever stores them loads them.
type Casbin struct {
	model    string                          // the model's text
	enforcer atomic.Pointer[casbin.Enforcer] // never changed once stored
}

// NewCasbin returns a Casbin evaluating the model opts names, with no
// rules yet, so it allows nothing until Load.
func NewCasbin(ctx context.Context, opts *AuthzOptions) (*Casbin, error) {
	c := &Casbin{model: rbacModel}
	if opts.Model != "" {
		text, err := os.ReadFile(opts.Model)
		if err != nil {
			return nil, fmt.Errorf("authz.model: %w", err)
		}
		c.model = string(text)
	}
	if err := c.Load(ctx, nil); err != nil {
		return nil, fmt.Errorf("authz.model: %w", err)
	}
	return c, nil
}

// Load replaces the rules with rules. A rule of a type the model does not
// define, or with another number of values than its type has, is an error,
// and Load then keeps the rules it had. Load copies the rules: the caller
// may reuse rules and their values once it returns.
func (c *Casbin) Load(ctx context.Context, rules []Rule) error {
	publish, err := c.Prepare(ctx, rules)
	if err != nil {
		return err
	}
	publish()
	return nil
}

// Prepare builds the rules into a snapshot without loading them, and
// returns publish, which puts the snapshot in force: a swap that cannot
// fail. The rules in force stay so until publish is called, and if it
// never is. A rule Load would reject is an error, with no publish.
// Prepare copies the rules: the caller may reuse them once it returns.
func (c *Casbin) Prepare(_ context.Context, rules []Rule) (publish func(), err error) {
	e, err := c.build(rules)
	if err != nil {
		return nil, err
	}
	return func() { c.enforcer.Store(e) }, nil
}

// build returns an enforcer of the model holding copies of rules.
func (c *Casbin) build(rules []Rule) (*casbin.Enforcer, error) {
	m, err := model.NewModelFromString(c.model)
	if err != nil {
		return nil, err
	}
	e, err := casbin.NewEnforcer(m)
	if err != nil {
		return nil, err
	}
	byType := map[string][][]string{}
	for _, r := range rules {
		// casbin takes a rule short of values, which then fails every Allow.
		def, ok := m[section(r.Type)][r.Type]
		if !ok {
			return nil, fmt.Errorf("the model defines no rule type %q", r.Type)
		}
		if len(r.Values) != len(def.Tokens) {
			return nil, fmt.Errorf("a rule of type %q has %d values, not %d", r.Type, len(r.Values), len(def.Tokens))
		}
		// A copy: casbin keeps the slice it is given.
		byType[r.Type] = append(byType[r.Type], slices.Clone(r.Values))
	}
	// All the rules of a type at once: the role links are built once per type.
	// Duplicates are added once.
	for typ, values := range byType {
		add := e.AddNamedPoliciesEx
		if section(typ) == "g" {
			add = e.AddNamedGroupingPoliciesEx
		}
		if _, err := add(typ, values); err != nil {
			return nil, fmt.Errorf("rules of type %q: %w", typ, err)
		}
	}
	return e, nil
}

// section returns the model section that defines the rule type typ: "g"
// (role_definition) for g, g2 and the like, "p" (policy_definition) for the
// rest.
func section(typ string) string {
	if strings.HasPrefix(typ, "g") {
		return "g"
	}
	return "p"
}

// Allow reports whether the rules let subject perform action on object.
func (c *Casbin) Allow(_ context.Context, subject, object, action string) (bool, error) {
	return c.enforcer.Load().Enforce(subject, object, action)
}
