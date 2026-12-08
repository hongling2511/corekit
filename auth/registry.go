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
	Strategy string      `mapstructure:"strategy"`
	JWT      JWTOptions  `mapstructure:"jwt"`
	HMAC     HMACOptions `mapstructure:"hmac"`

	registry *Registry // the registry made for the block, which knows the names
}

// NewOptions returns the default options: the auto strategy.
func NewOptions() *Options {
	return &Options{Strategy: "auto", JWT: newJWTOptions(), HMAC: newHMACOptions()}
}

// AddFlags declares the block's flags on fs.
func (o *Options) AddFlags(fs *pflag.FlagSet) {
	fs.StringVar(&o.Strategy, "auth.strategy", o.Strategy, "authentication strategy: basic, jwt, hmac, auto (Basic, Bearer or HMAC-SHA256 by the Authorization header) or one the program registers")
	o.JWT.addFlags(fs)
	o.HMAC.addFlags(fs)
}

// Complete does nothing; the block has no derived fields.
func (o *Options) Complete() error { return nil }

// Validate reports every invalid value, naming its key, and a strategy the
// block's registry does not hold. The strategy is an error when no registry
// was made for this block, or when the block is a copy of the one the
// registry was made for.
func (o *Options) Validate() error {
	errs := append(o.JWT.validate(), o.HMAC.validate()...)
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

// Deps are what strategies ask the program for. A strategy that needs one
// the program left nil fails to build.
type Deps struct {
	// Passwords checks user names and passwords, for basic.
	Passwords PasswordChecker
	// APIKeys finds the keys requests are signed with, for hmac.
	APIKeys APIKeyLookup
}

// Factory builds a strategy with deps.
type Factory func(deps Deps) (Strategy, error)

// Registry maps names to strategies and builds the one the configuration
// chooses. It belongs to whoever assembles the program: there is no
// package-level registry.
type Registry struct {
	opts      *Options
	factories map[string]Factory
}

// NewRegistry returns a registry for opts holding the built-in strategies
// basic, jwt (configured by auth.jwt), hmac (configured by auth.hmac) and
// auto (basic for Authorization: Basic, jwt for Bearer and, when the
// program supplies Deps.APIKeys, hmac for HMAC-SHA256), and makes
// opts.Validate check auth.strategy
// against it. Register adds the program's own. Make it on the block the
// options object holds, before the configuration loads.
func NewRegistry(opts *Options) *Registry {
	r := &Registry{opts: opts, factories: map[string]Factory{}}
	opts.registry = r
	r.Register("basic", func(deps Deps) (Strategy, error) {
		if deps.Passwords == nil {
			return nil, errors.New("auth: strategy basic needs a password checker")
		}
		return NewBasic(deps.Passwords), nil
	})
	r.Register("jwt", func(Deps) (Strategy, error) { return NewJWT(&opts.JWT) })
	r.Register("hmac", func(deps Deps) (Strategy, error) { return NewHMAC(&opts.HMAC, deps.APIKeys) })
	r.Register("auto", func(deps Deps) (Strategy, error) {
		basic, err := r.factories["basic"](deps)
		if err != nil {
			return nil, err
		}
		jwt, err := r.factories["jwt"](deps)
		if err != nil {
			return nil, err
		}
		byScheme := map[string]Strategy{"Basic": basic, "Bearer": jwt}
		if deps.APIKeys != nil {
			if byScheme[HMACScheme], err = r.factories["hmac"](deps); err != nil {
				return nil, err
			}
		}
		return NewAuto(byScheme), nil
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

// Build returns the strategy auth.strategy names, built with deps.
func (r *Registry) Build(deps Deps) (Strategy, error) {
	f := r.factories[r.opts.Strategy]
	if f == nil {
		return nil, fmt.Errorf("auth.strategy: unknown strategy %q", r.opts.Strategy)
	}
	return f(deps)
}
