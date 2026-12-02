package auth

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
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

// claims are a token's claims: the user as the subject; in orig_iat, when
// the login that began the chain of refreshes happened; and, in stp, a
// keyed digest of the user's credential stamp at that login.
type claims struct {
	jwt.RegisteredClaims
	OrigIssuedAt int64  `json:"orig_iat"`
	Stamp        string `json:"stp"`
}

// CredentialStamp returns the current credential stamp of the user with
// userID: a value that changes whenever the user's credentials do, such as
// their password hash. A user who no longer exists is
// errx.ErrUnauthenticated; any other error goes up as is.
type CredentialStamp func(ctx context.Context, userID string) (string, error)

// Issue returns a new token for id, whose credential stamp (see
// CredentialStamp) is stamp. The token carries only a digest of stamp, keyed
// with the signing key, never stamp itself.
func (j *JWT) Issue(_ context.Context, id Identity, stamp string) (Token, error) {
	return j.issue(id.UserID, j.digest(stamp), time.Now())
}

// digest returns the keyed digest of a credential stamp that tokens carry.
func (j *JWT) digest(stamp string) string {
	m := hmac.New(sha256.New, j.key)
	m.Write([]byte("corekit credential stamp\x00" + stamp))
	return base64.RawURLEncoding.EncodeToString(m.Sum(nil))
}

func (j *JWT) issue(userID, stamp string, login time.Time) (Token, error) {
	now := time.Now()
	exp := now.Add(j.opts.TTL)
	c := claims{
		RegisteredClaims: jwt.RegisteredClaims{
			Subject:   userID,
			IssuedAt:  jwt.NewNumericDate(now),
			ExpiresAt: jwt.NewNumericDate(exp),
		},
		OrigIssuedAt: login.Unix(),
		Stamp:        stamp,
	}
	s, err := jwt.NewWithClaims(jwt.SigningMethodHS256, c).SignedString(j.key)
	if err != nil {
		return Token{}, fmt.Errorf("sign token: %w", err)
	}
	return Token{Value: s, ExpiresAt: exp.Truncate(time.Second)}, nil
}

// Refresh exchanges a valid token for a new one, valid for a full TTL
// again, while the refresh window since its login lasts and its user's
// credentials, as current tells, have not changed since the login. An
// expired or invalid token, one past the window, one whose user no longer
// exists and one whose user's credential stamp changed are
// errx.ErrUnauthenticated.
func (j *JWT) Refresh(ctx context.Context, token string, current CredentialStamp) (Token, error) {
	c, err := j.parse(token)
	if err != nil {
		return Token{}, err
	}
	login := time.Unix(c.OrigIssuedAt, 0)
	if time.Since(login) > j.opts.RefreshWindow {
		return Token{}, errx.ErrUnauthenticated.Wrap(nil, "token past its refresh window")
	}
	stamp, err := current(ctx, c.Subject)
	if err != nil {
		return Token{}, err
	}
	if !hmac.Equal([]byte(j.digest(stamp)), []byte(c.Stamp)) {
		return Token{}, errx.ErrUnauthenticated.Wrap(nil, "credentials changed since the login")
	}
	return j.issue(c.Subject, c.Stamp, login)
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
