package auth

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/pflag"

	"github.com/hongling2511/corekit/errx"
)

// HMACScheme is the Authorization scheme of requests signed with an API key.
const HMACScheme = "HMAC-SHA256"

// MaxSignedBody is the largest body, in bytes, a signed request may carry:
// the strategy holds the body in memory to check its digest.
const MaxSignedBody = 1 << 20

// HMACOptions are the parameters of the HMAC strategy, under the key auth.hmac.
type HMACOptions struct {
	// MaxSkew is how far a request's timestamp may be from the server's
	// clock, either way, for the request to be accepted.
	MaxSkew time.Duration `mapstructure:"max_skew"`
}

func newHMACOptions() HMACOptions { return HMACOptions{MaxSkew: 5 * time.Minute} }

func (o *HMACOptions) addFlags(fs *pflag.FlagSet) {
	fs.DurationVar(&o.MaxSkew, "auth.hmac.max_skew", o.MaxSkew, "hmac: how far a signed request's timestamp may be from the server's clock, such as 5m")
}

func (o *HMACOptions) validate() []error {
	if o.MaxSkew <= 0 {
		return []error{fmt.Errorf("auth.hmac.max_skew: invalid value %s, want a positive duration", o.MaxSkew)}
	}
	return nil
}

// APIKey is a key that signs requests: the user it belongs to and the
// secret both sides compute signatures with.
type APIKey struct {
	UserID string
	Secret []byte
}

// APIKeyLookup returns the API key with keyID. A key that does not exist,
// or can no longer sign, is errx.ErrUnauthenticated; any other error (a
// database failure, say) goes up as is.
type APIKeyLookup func(ctx context.Context, keyID string) (APIKey, error)

// NewHMAC returns the strategy of requests signed with an API key, whose
// keys lookup finds. A request carries
//
//	Authorization: HMAC-SHA256 KeyID=<key ID>, Timestamp=<Unix seconds>, Signature=<hex>
//
// where Signature is the lowercase hex HMAC-SHA256, keyed with the key's
// secret, of these lines joined by "\n": "HMAC-SHA256", the method, the
// path as sent (escaped), the query string as sent (without "?"; empty
// when there is none), the timestamp, and the lowercase hex SHA-256 of the
// body (of no bytes when there is none). A request whose timestamp is more
// than o.MaxSkew from the server's clock is rejected. Nothing stops a
// signed request from being replayed within that window.
//
// The strategy reads the body to check its digest and leaves it to be read
// again; it reads it only once the key is found, and a body over
// MaxSignedBody bytes is rejected.
func NewHMAC(o *HMACOptions, lookup APIKeyLookup) (Strategy, error) {
	if err := errors.Join(o.validate()...); err != nil {
		return nil, err
	}
	if lookup == nil {
		return nil, errors.New("auth: strategy hmac needs an API key lookup")
	}
	return hmacStrategy{maxSkew: o.MaxSkew, lookup: lookup}, nil
}

type hmacStrategy struct {
	maxSkew time.Duration
	lookup  APIKeyLookup
}

func (h hmacStrategy) Authenticate(ctx context.Context, r *http.Request) (Identity, error) {
	headers := r.Header.Values("Authorization")
	if len(headers) != 1 {
		return Identity{}, errx.ErrUnauthenticated.Wrap(nil, "not exactly one Authorization header")
	}
	keyID, stamp, sig, ok := hmacParams(headers[0])
	if !ok {
		return Identity{}, errx.ErrUnauthenticated.Wrap(nil, "no HMAC signature")
	}
	ts, err := strconv.ParseInt(stamp, 10, 64)
	if err != nil {
		return Identity{}, errx.ErrUnauthenticated.Wrap(nil, "invalid HMAC timestamp")
	}
	if skew := time.Since(time.Unix(ts, 0)); skew > h.maxSkew || skew < -h.maxSkew {
		return Identity{}, errx.ErrUnauthenticated.Wrap(nil, "HMAC timestamp outside the allowed window")
	}
	want, err := hex.DecodeString(sig)
	if err != nil {
		return Identity{}, errx.ErrUnauthenticated.Wrap(nil, "invalid HMAC signature")
	}
	key, err := h.lookup(ctx, keyID)
	if err != nil {
		return Identity{}, err
	}
	bodyHash := sha256.New()
	if r.Body != nil && r.Body != http.NoBody {
		body, err := io.ReadAll(io.LimitReader(r.Body, MaxSignedBody+1))
		_ = r.Body.Close()
		r.Body = io.NopCloser(bytes.NewReader(body))
		if err != nil {
			return Identity{}, fmt.Errorf("read request body: %w", err)
		}
		if len(body) > MaxSignedBody {
			return Identity{}, errx.ErrUnauthenticated.Wrap(nil, "signed body too large")
		}
		bodyHash.Write(body)
	}
	m := hmac.New(sha256.New, key.Secret)
	m.Write([]byte(strings.Join([]string{
		HMACScheme, r.Method, r.URL.EscapedPath(), r.URL.RawQuery, stamp, hex.EncodeToString(bodyHash.Sum(nil)),
	}, "\n")))
	if !hmac.Equal(m.Sum(nil), want) {
		return Identity{}, errx.ErrUnauthenticated.Wrap(nil, "HMAC signature mismatch")
	}
	return Identity{UserID: key.UserID}, nil
}

// hmacParams returns the parameters of an Authorization: HMAC-SHA256
// header: exactly KeyID, Timestamp and Signature, each once and not empty.
func hmacParams(header string) (keyID, timestamp, signature string, ok bool) {
	scheme, params, _ := strings.Cut(header, " ")
	if !strings.EqualFold(scheme, HMACScheme) {
		return "", "", "", false
	}
	fields := map[string]string{}
	for _, p := range strings.Split(params, ",") {
		name, value, _ := strings.Cut(strings.TrimSpace(p), "=")
		if _, dup := fields[name]; dup || value == "" {
			return "", "", "", false
		}
		fields[name] = value
	}
	keyID, timestamp, signature = fields["KeyID"], fields["Timestamp"], fields["Signature"]
	return keyID, timestamp, signature, len(fields) == 3 && keyID != "" && timestamp != "" && signature != ""
}
