package auth

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/spf13/pflag"

	"github.com/hongling2511/corekit/errx"
)

// minKeyLen is the shortest signing key accepted: HS256 wants at least as
// many bytes as its hash.
const minKeyLen = 32

// JWTOptions are the parameters of the JWT strategy, under the key auth.jwt.
type JWTOptions struct {
	// Key signs and verifies tokens (HS256), at least 32 bytes. Required to
	// issue or accept tokens; a secret, redacted when printed.
	Key string `mapstructure:"key" secret:"true"`
	// TTL is how long a token is valid after it is issued.
	TTL time.Duration `mapstructure:"ttl"`
	// RefreshWindow is how long after the login a still-valid token may be
	// exchanged for a new one; 0 turns refreshing off.
	RefreshWindow time.Duration `mapstructure:"refresh_window"`
}

func newJWTOptions() JWTOptions { return JWTOptions{TTL: time.Hour, RefreshWindow: 24 * time.Hour} }

func (o *JWTOptions) addFlags(fs *pflag.FlagSet) {
	fs.StringVar(&o.Key, "auth.jwt.key", o.Key, "jwt: HS256 signing key, at least 32 bytes; required to issue or accept tokens")
	fs.DurationVar(&o.TTL, "auth.jwt.ttl", o.TTL, "jwt: how long a token is valid, such as 1h")
	fs.DurationVar(&o.RefreshWindow, "auth.jwt.refresh_window", o.RefreshWindow, "jwt: how long after the login a valid token may be refreshed, such as 24h; 0 turns refreshing off")
}

func (o *JWTOptions) validate() []error {
	var errs []error
	if o.Key != "" && len(o.Key) < minKeyLen {
		errs = append(errs, fmt.Errorf("auth.jwt.key: must be at least %d bytes", minKeyLen))
	}
	if o.TTL <= 0 {
		errs = append(errs, fmt.Errorf("auth.jwt.ttl: invalid value %s, want a positive duration", o.TTL))
	}
	if o.RefreshWindow < 0 {
		errs = append(errs, errors.New("auth.jwt.refresh_window: must not be negative"))
	}
	return errs
}

// Token is an issued JWT.
type Token struct {
	Value     string    // the signed token
	ExpiresAt time.Time // when it stops being valid
}

// JWT issues, refreshes and verifies HS256 JSON Web Tokens. As a Strategy it
// accepts Authorization: Bearer <token>.
type JWT struct {
	opts JWTOptions
	key  []byte
}

// NewJWT returns the JWT strategy configured by o; o.Key must be set.
func NewJWT(o *JWTOptions) (*JWT, error) {
	errs := o.validate()
	if o.Key == "" {
		errs = append(errs, errors.New("auth.jwt.key: must be set to issue or accept tokens"))
	}
	if err := errors.Join(errs...); err != nil {
		return nil, err
	}
	return &JWT{opts: *o, key: []byte(o.Key)}, nil
}

// claims are a token's claims: the user as the subject and, in orig_iat,
// when the login that began the chain of refreshes happened.
type claims struct {
	jwt.RegisteredClaims
	OrigIssuedAt int64 `json:"orig_iat"`
}

// Issue returns a new token for id.
func (j *JWT) Issue(_ context.Context, id Identity) (Token, error) {
	return j.issue(id.UserID, time.Now())
}

func (j *JWT) issue(userID string, login time.Time) (Token, error) {
	now := time.Now()
	exp := now.Add(j.opts.TTL)
	c := claims{
		RegisteredClaims: jwt.RegisteredClaims{
			Subject:   userID,
			IssuedAt:  jwt.NewNumericDate(now),
			ExpiresAt: jwt.NewNumericDate(exp),
		},
		OrigIssuedAt: login.Unix(),
	}
	s, err := jwt.NewWithClaims(jwt.SigningMethodHS256, c).SignedString(j.key)
	if err != nil {
		return Token{}, fmt.Errorf("sign token: %w", err)
	}
	return Token{Value: s, ExpiresAt: exp.Truncate(time.Second)}, nil
}

// Refresh exchanges a valid token for a new one, valid for a full TTL
// again, while the refresh window since its login lasts. An expired or
// invalid token, or one past the window, is errx.ErrUnauthenticated.
func (j *JWT) Refresh(_ context.Context, token string) (Token, error) {
	c, err := j.parse(token)
	if err != nil {
		return Token{}, err
	}
	login := time.Unix(c.OrigIssuedAt, 0)
	if time.Since(login) > j.opts.RefreshWindow {
		return Token{}, errx.ErrUnauthenticated.Wrap(nil, "token past its refresh window")
	}
	return j.issue(c.Subject, login)
}

// Authenticate returns the identity of the request's bearer token.
func (j *JWT) Authenticate(_ context.Context, r *http.Request) (Identity, error) {
	tok, ok := bearerToken(r)
	if !ok {
		return Identity{}, errx.ErrUnauthenticated.Wrap(nil, "no bearer token")
	}
	c, err := j.parse(tok)
	if err != nil {
		return Identity{}, err
	}
	return Identity{UserID: c.Subject}, nil
}

// parse verifies token and returns its claims.
func (j *JWT) parse(token string) (*claims, error) {
	var c claims
	_, err := jwt.ParseWithClaims(token, &c, func(*jwt.Token) (any, error) { return j.key, nil },
		jwt.WithValidMethods([]string{jwt.SigningMethodHS256.Alg()}),
		jwt.WithExpirationRequired(), jwt.WithIssuedAt())
	if err != nil {
		return nil, errx.ErrUnauthenticated.Wrap(err, "invalid token")
	}
	if c.Subject == "" {
		return nil, errx.ErrUnauthenticated.Wrap(nil, "token without a subject")
	}
	return &c, nil
}
