package middleware

import (
	"errors"
	"fmt"
	"slices"

	"github.com/gin-gonic/gin"
	"github.com/spf13/pflag"
)

// Options is the optional-middleware options block. Embed it in an options
// object under the key "middleware"; its flags are --middleware.enabled and
// the parameters of the built-in optional middlewares.
type Options struct {
	// Enabled names the optional middlewares to install, in order. They run
	// after the fixed chain; a name missing here is not installed.
	Enabled   []string         `mapstructure:"enabled"`
	CORS      CORSOptions      `mapstructure:"cors"`
	Timeout   TimeoutOptions   `mapstructure:"timeout"`
	RateLimit RateLimitOptions `mapstructure:"ratelimit"`

	registry *Registry // the registry made for the block, which knows the names
}

// NewOptions returns the default options: no optional middleware enabled.
func NewOptions() *Options {
	return &Options{Enabled: []string{}, CORS: newCORSOptions(), Timeout: newTimeoutOptions(), RateLimit: newRateLimitOptions()}
}

// AddFlags declares the block's flags on fs.
func (o *Options) AddFlags(fs *pflag.FlagSet) {
	fs.StringSliceVar(&o.Enabled, "middleware.enabled", o.Enabled, "optional middlewares to install after the fixed chain, in order, such as cors,timeout,ratelimit,auth")
	o.CORS.addFlags(fs)
	o.Timeout.addFlags(fs)
	o.RateLimit.addFlags(fs)
}

// Complete does nothing; the block has no derived fields.
func (o *Options) Complete() error { return nil }

// Validate reports every invalid value, naming its key, and every enabled
// name the block's registry does not hold (see Registry.Validate). Enabled
// names are an error when no registry was made for this block, or when the
// block is a copy of the one the registry was made for.
func (o *Options) Validate() error {
	var errs []error
	seen := map[string]bool{}
	for _, name := range o.Enabled {
		switch {
		case name == "":
			errs = append(errs, errors.New("middleware.enabled: empty middleware name"))
		case seen[name]:
			errs = append(errs, fmt.Errorf("middleware.enabled: middleware %q is listed twice", name))
		}
		seen[name] = true
	}
	errs = append(errs, o.CORS.validate()...)
	errs = append(errs, o.Timeout.validate()...)
	errs = append(errs, o.RateLimit.validate()...)
	switch {
	case len(o.Enabled) == 0:
	case o.registry == nil:
		errs = append(errs, errors.New("middleware.enabled: no middleware registry checks the names; make one with middleware.NewRegistry on this block before the configuration loads"))
	case o.registry.opts != o:
		errs = append(errs, errors.New("middleware.enabled: the middleware registry was made for another copy of this block; make it with middleware.NewRegistry on the block the options object holds"))
	default:
		errs = append(errs, o.registry.Validate())
	}
	return errors.Join(errs...)
}

// Factory builds an optional middleware. fail answers a request with the
// failure response for an error.
type Factory func(fail FailFunc) gin.HandlerFunc

// Registry maps names to optional middlewares and builds the ones the
// configuration enables. It belongs to whoever assembles the server: there
// is no package-level registry.
type Registry struct {
	opts      *Options
	factories map[string]Factory
	auth      Authenticator // the built-in auth's; nil until SetAuthenticator
	public    []string      // the routes auth lets through
}

// NewRegistry returns a registry for opts holding the built-in optional
// middlewares, and makes opts.Validate check the enabled names against it.
// Register adds the program's own. Make it on the block the options object
// holds, before the configuration loads; only the latest registry made for
// a block is checked.
func NewRegistry(opts *Options) *Registry {
	r := &Registry{opts: opts, factories: map[string]Factory{}}
	opts.registry = r
	r.Register("cors", func(FailFunc) gin.HandlerFunc { return CORS(opts.CORS) })
	r.Register("timeout", func(fail FailFunc) gin.HandlerFunc { return Timeout(opts.Timeout, fail) })
	r.Register("ratelimit", func(fail FailFunc) gin.HandlerFunc { return RateLimit(opts.RateLimit, fail) })
	r.Register("auth", func(fail FailFunc) gin.HandlerFunc { return Auth(r.auth, r.public, fail) })
	return r
}

// SetAuthenticator gives the built-in optional middleware "auth" (see Auth)
// its authenticator and the route templates it lets through without
// authentication. Set it before Build when "auth" may be enabled.
func (r *Registry) SetAuthenticator(a Authenticator, public ...string) {
	r.auth = a
	r.public = public
}

// Register adds the optional middleware name, built by f. Register at
// start-up: an empty name, a nil factory or a name registered twice is a
// programming error and panics.
func (r *Registry) Register(name string, f Factory) {
	switch {
	case name == "":
		panic("middleware: Register with an empty name")
	case f == nil:
		panic(fmt.Sprintf("middleware: Register %q with a nil factory", name))
	case r.factories[name] != nil:
		panic(fmt.Sprintf("middleware: %q is already registered", name))
	}
	r.factories[name] = f
}

// Validate reports every name the options enable that is not registered.
// The options block's Validate calls it, so start-up validation rejects the
// name once the registry, made before the configuration loads, holds all of
// the program's middlewares.
func (r *Registry) Validate() error {
	var errs []error
	for _, name := range r.opts.Enabled {
		if r.factories[name] == nil {
			errs = append(errs, fmt.Errorf("middleware.enabled: unknown middleware %q", name))
		}
	}
	return errors.Join(errs...)
}

// Build returns the middlewares the options enable, in their order, each
// built with fail. A name that is not registered is an error naming it (see
// Validate).
func (r *Registry) Build(fail FailFunc) ([]gin.HandlerFunc, error) {
	if err := r.Validate(); err != nil {
		return nil, err
	}
	if r.auth == nil && slices.Contains(r.opts.Enabled, "auth") {
		return nil, errors.New("middleware.enabled: auth is enabled but the program set no authenticator (Registry.SetAuthenticator)")
	}
	out := make([]gin.HandlerFunc, 0, len(r.opts.Enabled))
	for _, name := range r.opts.Enabled {
		out = append(out, r.factories[name](fail))
	}
	return out, nil
}
