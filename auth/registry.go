package auth

import (
	"errors"
	"fmt"

	"github.com/spf13/pflag"
)

// Options is the authentication options block. Embed it in an options
// object under the key "auth"; its flags are --auth.strategy and the
// parameters of the built-in strategies.
type Options struct {
	// Strategy names the strategy that authenticates requests, one the
	// block's registry holds: basic, jwt, auto or a program's own.
	Strategy string     `mapstructure:"strategy"`
	JWT      JWTOptions `mapstructure:"jwt"`

	registry *Registry // the registry made for the block, which knows the names
}

// NewOptions returns the default options: the auto strategy.
func NewOptions() *Options { return &Options{Strategy: "auto", JWT: newJWTOptions()} }

// AddFlags declares the block's flags on fs.
func (o *Options) AddFlags(fs *pflag.FlagSet) {
	fs.StringVar(&o.Strategy, "auth.strategy", o.Strategy, "authentication strategy: basic, jwt, auto (Basic or Bearer by the Authorization header) or one the program registers")
	o.JWT.addFlags(fs)
}

// Complete does nothing; the block has no derived fields.
func (o *Options) Complete() error { return nil }

// Validate reports every invalid value, naming its key, and a strategy the
// block's registry does not hold. The strategy is an error when no registry
// was made for this block, or when the block is a copy of the one the
// registry was made for.
func (o *Options) Validate() error {
	errs := o.JWT.validate()
	switch {
	case o.Strategy == "":
		errs = append(errs, errors.New("auth.strategy: must not be empty"))
	case o.registry == nil:
		errs = append(errs, errors.New("auth.strategy: no strategy registry checks the name; make one with auth.NewRegistry on this block before the configuration loads"))
	case o.registry.opts != o:
		errs = append(errs, errors.New("auth.strategy: the strategy registry was made for another copy of this block; make it with auth.NewRegistry on the block the options object holds"))
	case o.registry.factories[o.Strategy] == nil:
		errs = append(errs, fmt.Errorf("auth.strategy: unknown strategy %q", o.Strategy))
	}
	return errors.Join(errs...)
}

// Factory builds a strategy. passwords checks the user names and passwords
// of strategies that take them, such as basic; it may be nil when none does.
type Factory func(passwords PasswordChecker) (Strategy, error)

// Registry maps names to strategies and builds the one the configuration
// chooses. It belongs to whoever assembles the program: there is no
// package-level registry.
type Registry struct {
	opts      *Options
	factories map[string]Factory
}

// NewRegistry returns a registry for opts holding the built-in strategies
// basic, jwt (configured by auth.jwt) and auto (basic for Authorization:
// Basic, jwt for Bearer), and makes opts.Validate check auth.strategy
// against it. Register adds the program's own. Make it on the block the
// options object holds, before the configuration loads.
func NewRegistry(opts *Options) *Registry {
	r := &Registry{opts: opts, factories: map[string]Factory{}}
	opts.registry = r
	r.Register("basic", func(passwords PasswordChecker) (Strategy, error) {
		if passwords == nil {
			return nil, errors.New("auth: strategy basic needs a password checker")
		}
		return NewBasic(passwords), nil
	})
	r.Register("jwt", func(PasswordChecker) (Strategy, error) { return NewJWT(&opts.JWT) })
	r.Register("auto", func(passwords PasswordChecker) (Strategy, error) {
		basic, err := r.factories["basic"](passwords)
		if err != nil {
			return nil, err
		}
		jwt, err := r.factories["jwt"](passwords)
		if err != nil {
			return nil, err
		}
		return NewAuto(map[string]Strategy{"Basic": basic, "Bearer": jwt}), nil
	})
	return r
}

// Register adds the strategy name, built by f. Register at start-up: an
// empty name, a nil factory or a name registered twice is a programming
// error and panics.
func (r *Registry) Register(name string, f Factory) {
	switch {
	case name == "":
		panic("auth: Register with an empty name")
	case f == nil:
		panic(fmt.Sprintf("auth: Register %q with a nil factory", name))
	case r.factories[name] != nil:
		panic(fmt.Sprintf("auth: strategy %q is already registered", name))
	}
	r.factories[name] = f
}

// Build returns the strategy auth.strategy names, built with passwords.
func (r *Registry) Build(passwords PasswordChecker) (Strategy, error) {
	f := r.factories[r.opts.Strategy]
	if f == nil {
		return nil, fmt.Errorf("auth.strategy: unknown strategy %q", r.opts.Strategy)
	}
	return f(passwords)
}
