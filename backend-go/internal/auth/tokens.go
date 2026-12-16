// Package auth is the family login: the hub's tokens and cookies, who is asking, and the guards of the routes.
package auth

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"math"
	"strconv"
	"time"

	"github.com/golang-jwt/jwt/v5"

	"github.com/frankandreas/family-hub/backend/internal/keys"
)

const (
	issuer = "family-hub"
	// TokenLifetime is how long a login lasts without the hub being opened.
	TokenLifetime = 30 * 24 * time.Hour
)

// The two types of token (typ) of a login.
const (
	// TypeSession is the token every app at home gets.
	TypeSession = "session"
	// TypeManage is the token only the hub gets: managing people, PINs and apps needs it as well.
	TypeManage = "manage"
)

// Claims are what a valid token says.
type Claims struct {
	// Subject is the person's id.
	Subject string
	// Type is TypeSession or TypeManage.
	Type string
	// JTI is the login's id in a session token, which lets "Log out" end exactly this login; SID is the same id in its
	// manage token. The one the type needs is never empty.
	JTI, SID string
	// Version is the person's token_version at the login: "Log out everywhere" counts it up.
	Version int64
	Expires time.Time
}

// Tokens issues and checks the hub's tokens.
type Tokens struct {
	key    *keys.Key
	now    func() time.Time
	parser *jwt.Parser
}

// NewTokens returns the tokens signed with this key, by this clock.
func NewTokens(k *keys.Key, now func() time.Time) *Tokens {
	return &Tokens{key: k, now: now, parser: jwt.NewParser(
		jwt.WithValidMethods([]string{jwt.SigningMethodEdDSA.Alg()}),
		jwt.WithIssuer(issuer),
		jwt.WithExpirationRequired(),
		jwt.WithIssuedAt(),
		jwt.WithTimeFunc(now),
		jwt.WithStrictDecoding(),
	)}
}

// Issue makes the two tokens of a login. A renewed login keeps its id (jti); "" is a new login.
func (t *Tokens) Issue(personID, version int64, jti string) (session, manage string, err error) {
	if jti == "" {
		jti = randomHex(16)
	}
	expires := t.now().Add(TokenLifetime).Unix()
	// "rev": every issue is a new token string, also within the same second (the apps key their kept answers by the
	// token)
	rev := randomHex(4)
	sign := func(typ, idClaim string) (string, error) {
		token := jwt.NewWithClaims(jwt.SigningMethodEdDSA, jwt.MapClaims{
			"iss":   issuer,
			"sub":   strconv.FormatInt(personID, 10),
			"ver":   version,
			"exp":   expires,
			"rev":   rev,
			"typ":   typ,
			idClaim: jti,
		})
		token.Header["kid"] = t.key.ID
		signed, err := token.SignedString(t.key.Private)
		if err != nil {
			return "", fmt.Errorf("signing the %s token: %w", typ, err)
		}
		return signed, nil
	}
	if session, err = sign(TypeSession, "jti"); err != nil {
		return "", "", err
	}
	if manage, err = sign(TypeManage, "sid"); err != nil {
		return "", "", err
	}
	return session, manage, nil
}

func randomHex(bytes int) string {
	b := make([]byte, bytes)
	_, _ = rand.Read(b) // never fails
	return hex.EncodeToString(b)
}

// Claims are those of a hub token of this type, if it is ours and valid now. Any other token, and any doubt, is false.
// It also refuses what Python's check let through for its callers to refuse: a token without a person, a version or the
// login's id.
func (t *Tokens) Claims(token, typ string) (Claims, bool) {
	claims := jwt.MapClaims{}
	parsed, err := t.parser.ParseWithClaims(token, claims, func(*jwt.Token) (any, error) {
		return t.key.Private.Public(), nil
	})
	if err != nil || !plainHeader(parsed.Header) || !plainClaims(claims) {
		return Claims{}, false
	}
	version, hasVersion := whole(claims["ver"])
	expires, hasExpires := whole(claims["exp"])
	c := Claims{Version: version, Expires: time.Unix(expires, 0).UTC()}
	if !hasVersion || !hasExpires {
		return Claims{}, false
	}
	for name, to := range map[string]*string{"sub": &c.Subject, "typ": &c.Type, "jti": &c.JTI, "sid": &c.SID} {
		value, there := claims[name]
		if !there {
			continue
		}
		text, ok := value.(string)
		if !ok {
			return Claims{}, false
		}
		*to = text
	}
	hasID := typ == TypeSession && c.JTI != "" || typ == TypeManage && c.SID != ""
	if c.Subject == "" || c.Type != typ || !hasID {
		return Claims{}, false
	}
	return c, true
}

// plainHeader refuses what PyJWT does and golang-jwt doesn't look at: extensions the reader must know (crit, b64) and a
// key id that is no text. The hub's tokens have no extensions.
func plainHeader(header map[string]any) bool {
	_, crit := header["crit"]
	_, b64 := header["b64"]
	kid, hasKID := header["kid"]
	_, text := kid.(string)
	return !crit && !b64 && (!hasKID || text)
}

// plainClaims refuses a token meant for somebody else (aud), as PyJWT does, and times golang-jwt would misread.
func plainClaims(claims jwt.MapClaims) bool {
	if _, there := claims["aud"]; there {
		return false
	}
	for _, name := range []string{"iat", "nbf"} {
		if value, there := claims[name]; there {
			if _, ok := whole(value); !ok {
				return false
			}
		}
	}
	return true
}

// whole is a claim that is a whole number from 0 to the end of the year 9999 in seconds: beyond that golang-jwt's times
// overflow, and a token valid in a far future would count as valid now.
func whole(claim any) (int64, bool) {
	const last = 253402300799
	n, ok := claim.(float64)
	if !ok || n != math.Trunc(n) || n < 0 || n > last {
		return 0, false
	}
	return int64(n), true
}
