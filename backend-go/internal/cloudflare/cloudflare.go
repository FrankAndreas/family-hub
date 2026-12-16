// Package cloudflare is the login from outside: Cloudflare Access. Every request through the tunnel carries Cloudflare's
// signed token with the person's e-mail address; it is checked against the team's public keys and the Access
// applications' audiences (CF_AUDIENCE). Without CF_TEAM_DOMAIN and CF_AUDIENCE nobody is logged in from outside.
package cloudflare

import (
	"context"
	"crypto/rsa"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math/big"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/golang-jwt/jwt/v5"

	"github.com/frankandreas/family-hub/backend/internal/pytext"
)

const (
	// keysFor is how long fetched keys are used. Cloudflare rotates its keys every few weeks and keeps the old one valid
	// meanwhile; an hour is plenty.
	keysFor = time.Hour
	// refetchAfter: a token with an unknown key id (a new key) fetches the keys again, but at most this often; so does a
	// failed fetch.
	refetchAfter = time.Minute
	timeout      = 10 * time.Second
	// maxAnswer is far more than Cloudflare's two or three keys take.
	maxAnswer = 1 << 20
)

// Client checks Cloudflare's tokens.
type Client struct {
	// Fetch gets the keys' address; tests replace it.
	Fetch func(ctx context.Context, url string) ([]byte, error)

	team      string
	audiences []string
	now       func() time.Time

	// fetching is held by the one request that fetches the keys. It is apart from mu, so those whose key is known
	// don't wait for Cloudflare.
	fetching chan struct{}
	mu       sync.Mutex // guards the fields below
	keys     map[string]*rsa.PublicKey
	fetched  time.Time
}

// New checks the tokens of this team (CF_TEAM_DOMAIN), made for one of these audiences (CF_AUDIENCE).
func New(team string, audiences []string, now func() time.Time) *Client {
	return &Client{Fetch: fetch, team: team, audiences: audiences, now: now, fetching: make(chan struct{}, 1)}
}

// Email is the address, casefolded, of the person a valid token names. It must be made for this audience (an app's own
// Access application, hub#12), or with "" for any of the hub's. Any doubt is false.
func (c *Client) Email(ctx context.Context, token, audience string) (string, bool) {
	audiences := c.audiences
	if audience != "" {
		audiences = []string{audience}
	}
	if token == "" || c.team == "" || len(audiences) == 0 {
		return "", false
	}
	claims := jwt.MapClaims{}
	_, err := jwt.NewParser(
		jwt.WithValidMethods([]string{jwt.SigningMethodRS256.Alg()}),
		jwt.WithIssuer("https://"+c.team),
		jwt.WithAudience(audiences...),
		jwt.WithExpirationRequired(),
		jwt.WithIssuedAt(),
		jwt.WithTimeFunc(c.now),
		jwt.WithStrictDecoding(),
	).ParseWithClaims(token, claims, func(token *jwt.Token) (any, error) {
		// Extensions the reader must know: Cloudflare uses none
		for _, name := range []string{"crit", "b64"} {
			if _, there := token.Header[name]; there {
				return nil, fmt.Errorf("the header %s", name)
			}
		}
		kid, _ := token.Header["kid"].(string)
		if key := c.key(ctx, kid); key != nil {
			return key, nil
		}
		return nil, errors.New("no such key")
	})
	if err != nil {
		return "", false
	}
	text, _ := claims["email"].(string)
	email := pytext.Casefold(pytext.Strip(text))
	return email, email != ""
}

// key is the team's key with this id, nil without one. The keys are fetched at most once an hour, and again (at most
// once a minute) for an id they lack: Cloudflare has rotated, or the last fetch failed.
func (c *Client) key(ctx context.Context, kid string) *rsa.PublicKey {
	key, current := c.known(kid)
	if current {
		return key
	}
	select {
	case c.fetching <- struct{}{}:
		defer func() { <-c.fetching }()
	case <-ctx.Done():
		return nil
	}
	// Another request may have fetched them while this one waited
	if key, current = c.known(kid); current {
		return key
	}
	started := c.now()
	// The keys are for every request: that this one goes away doesn't end the fetch
	fetching, cancel := context.WithTimeout(context.WithoutCancel(ctx), timeout)
	defer cancel()
	keys, err := c.load(fetching)
	if err != nil {
		// Then nobody gets in until the next try
		slog.Warn("Cloudflare Access keys not readable", "error", kind(err))
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.keys, c.fetched = keys, started
	return keys[kid]
}

// known is the key with this id among those fetched, and whether that still holds: otherwise they must be fetched.
func (c *Client) known(kid string) (key *rsa.PublicKey, current bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.fetched.IsZero() {
		return nil, false
	}
	key, age := c.keys[kid], c.now().Sub(c.fetched)
	return key, age <= keysFor && (key != nil || age <= refetchAfter)
}

// load is the team's public keys by their id.
func (c *Client) load(ctx context.Context) (map[string]*rsa.PublicKey, error) {
	content, err := c.Fetch(ctx, "https://"+c.team+"/cdn-cgi/access/certs")
	if err != nil {
		return nil, err
	}
	var answer struct{ Keys []json.RawMessage }
	if err := json.Unmarshal(content, &answer); err != nil {
		return nil, err
	}
	keys := map[string]*rsa.PublicKey{}
	for _, raw := range answer.Keys {
		// A key of another kind doesn't matter: a token that needs it is refused
		if kid, key := readKey(raw); key != nil {
			keys[kid] = key
		}
	}
	return keys, nil
}

// readKey reads an RSA key (RFC 7517); nil for anything else.
func readKey(raw json.RawMessage) (kid string, key *rsa.PublicKey) {
	var jwk struct{ Kid, Kty, N, E string }
	if json.Unmarshal(raw, &jwk) != nil || jwk.Kid == "" || jwk.Kty != "RSA" {
		return "", nil
	}
	n, e := number(jwk.N), number(jwk.E)
	if n.Sign() <= 0 || e.Sign() <= 0 || e.BitLen() > 31 {
		return "", nil
	}
	return jwk.Kid, &rsa.PublicKey{N: n, E: int(e.Int64())}
}

// number is the base64url number; 0 for anything else.
func number(text string) *big.Int {
	content, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(text, "="))
	if err != nil {
		return new(big.Int)
	}
	return new(big.Int).SetBytes(content)
}

func fetch(ctx context.Context, url string) ([]byte, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	answer, err := http.DefaultClient.Do(request)
	if err != nil {
		return nil, err
	}
	defer answer.Body.Close()
	if answer.StatusCode != http.StatusOK {
		return nil, statusError(answer.StatusCode)
	}
	return io.ReadAll(io.LimitReader(answer.Body, maxAnswer))
}

// statusError is an answer that is no success.
type statusError int

func (e statusError) Error() string { return fmt.Sprintf("status %d", int(e)) }

// kind says what went wrong without the error's text, which has addresses in it.
func kind(err error) string {
	var status statusError
	var slow net.Error
	switch {
	case errors.As(err, &status):
		return status.Error()
	case errors.As(err, &slow) && slow.Timeout():
		return "timeout"
	}
	for inner := errors.Unwrap(err); inner != nil; inner = errors.Unwrap(err) {
		err = inner
	}
	return fmt.Sprintf("%T", err)
}
