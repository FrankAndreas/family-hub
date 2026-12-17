package auth_test

import (
	"crypto/ed25519"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"

	"github.com/frankandreas/family-hub/backend/internal/auth"
	"github.com/frankandreas/family-hub/backend/internal/keys"
)

// python is what the Python backend made (testdata/logins.json, with PUBLIC-TEST-KEY.pem).
type python struct {
	Made            int64
	KID             string
	JWKS            any
	Session, Manage struct {
		Token  string
		Claims struct {
			Sub, Typ, JTI, SID string
			Ver, Exp           int64
		}
	}
	SetCookie []struct {
		Domain                  string
		Secure                  bool
		Session, Manage, Device string
		RenewMarker             string `json:"renew_marker"`
		Clear                   []string
	} `json:"set_cookie"`
	CookiesRead []struct {
		Headers    []string
		HubSession string `json:"hub_session"`
	} `json:"cookies_read"`
}

func fromPython(t *testing.T) (p python) {
	t.Helper()
	content, err := os.ReadFile("testdata/logins.json")
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(content, &p); err != nil {
		t.Fatal(err)
	}
	return p
}

// publicTestKey is the key of Python's tokens. It is for tests only, and public.
func publicTestKey(t *testing.T) *keys.Key {
	t.Helper()
	content, err := os.ReadFile("testdata/PUBLIC-TEST-KEY.pem")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, keys.File), content, 0o600); err != nil {
		t.Fatal(err)
	}
	return newKey(t, dir)
}

func newKey(t *testing.T, dir string) *keys.Key {
	t.Helper()
	key, err := keys.Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	return key
}

var noon = time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)

func at(when time.Time) func() time.Time { return func() time.Time { return when } }

func issue(t *testing.T, tokens *auth.Tokens, jti string) (session, manage string) {
	t.Helper()
	session, manage, err := tokens.Issue(7, 3, jti)
	if err != nil {
		t.Fatal(err)
	}
	return session, manage
}

func TestPythonsKeyAndTokens(t *testing.T) {
	p, key := fromPython(t), publicTestKey(t)
	if key.ID != p.KID {
		t.Errorf("kid %s, want %s", key.ID, p.KID)
	}
	var jwks any
	if content, err := json.Marshal(key.JWKS()); err != nil {
		t.Error(err)
	} else if err := json.Unmarshal(content, &jwks); err != nil || !reflect.DeepEqual(jwks, p.JWKS) {
		t.Errorf("JWKS %s, want %v", content, p.JWKS)
	}
	tokens := auth.NewTokens(key, at(time.Unix(p.Made, 0)))
	for _, c := range []struct{ token, typ string }{{p.Session.Token, "session"}, {p.Manage.Token, "manage"}} {
		of := p.Session.Claims
		if c.typ == "manage" {
			of = p.Manage.Claims
		}
		want := auth.Claims{Subject: of.Sub, Type: of.Typ, JTI: of.JTI, SID: of.SID, Version: of.Ver,
			Expires: time.Unix(of.Exp, 0).UTC()}
		if got, ok := tokens.Claims(c.token, c.typ); !ok || got != want {
			t.Errorf("%s: %+v %v, want %+v", c.typ, got, ok, want)
		}
	}
}

// The apps check Go's tokens as they do Python's.
func TestIssuedTokensAreAsPythons(t *testing.T) {
	p, key := fromPython(t), publicTestKey(t)
	session, manage := issue(t, auth.NewTokens(key, at(noon)), "")
	parts := func(token string) (header, claims map[string]any) {
		t.Helper()
		claims = map[string]any{}
		parsed, _, err := jwt.NewParser().ParseUnverified(token, jwt.MapClaims(claims))
		if err != nil {
			t.Fatal(err)
		}
		return parsed.Header, claims
	}
	for _, c := range []struct{ gos, pythons, id string }{
		{session, p.Session.Token, "jti"}, {manage, p.Manage.Token, "sid"},
	} {
		header, claims := parts(c.gos)
		wantHeader, want := parts(c.pythons)
		if !reflect.DeepEqual(header, wantHeader) {
			t.Errorf("header %v, want %v", header, wantHeader)
		}
		// These differ from login to login, but not in their form
		for _, name := range []string{"rev", c.id} {
			got, _ := claims[name].(string)
			if len(got) != len(want[name].(string)) || strings.Trim(got, "0123456789abcdef") != "" {
				t.Errorf("%s is %q, Python's %q", name, got, want[name])
			}
			want[name] = claims[name]
		}
		want["sub"], want["ver"] = "7", 3.0
		want["exp"] = float64(noon.Add(30 * 24 * time.Hour).Unix())
		if !reflect.DeepEqual(claims, want) {
			t.Errorf("claims %v, want %v", claims, want)
		}
	}
}

func TestARenewedLoginKeepsItsID(t *testing.T) {
	tokens := auth.NewTokens(publicTestKey(t), at(noon))
	first, _ := issue(t, tokens, "")
	login, ok := tokens.Claims(first, "session")
	if !ok || login.JTI == "" {
		t.Fatalf("%+v %v", login, ok)
	}
	session, manage := issue(t, tokens, login.JTI)
	// Also within one second: the apps keep the hub's answers by the token
	if session == first {
		t.Error("the same token again")
	}
	if c, ok := tokens.Claims(session, "session"); !ok || c.JTI != login.JTI {
		t.Errorf("session %+v %v, want jti %s", c, ok, login.JTI)
	}
	if c, ok := tokens.Claims(manage, "manage"); !ok || c.SID != login.JTI {
		t.Errorf("manage %+v %v, want sid %s", c, ok, login.JTI)
	}
	other, _ := issue(t, tokens, "")
	if c, _ := tokens.Claims(other, "session"); c.JTI == login.JTI {
		t.Error("two logins have one id")
	}
}

// Hub hardening (spec 2026-10-30)
func TestManageTokenIsNoSession(t *testing.T) {
	tokens := auth.NewTokens(publicTestKey(t), at(noon))
	_, manage := issue(t, tokens, "")
	if _, ok := tokens.Claims(manage, "session"); ok {
		t.Error("the manage token is a login")
	}
}

func TestOneKindOfTokenNeverCountsAsTheOther(t *testing.T) {
	key := publicTestKey(t)
	tokens := auth.NewTokens(key, at(noon))
	session, manage := issue(t, tokens, "")
	// A manage token given as the login cookie is no login, even with a made-up id of a login
	withJTI := signed(t, key, changed(manageClaims, jwt.MapClaims{"jti": "x"}))
	for _, c := range []struct {
		name, token, typ string
		want             bool
	}{
		{"session", session, "session", true},
		{"session", session, "manage", false},
		{"manage", manage, "manage", true},
		{"manage", manage, "session", false},
		{"manage with jti", withJTI, "manage", true},
		{"manage with jti", withJTI, "session", false},
		{"session", session, "", false},
	} {
		if _, ok := tokens.Claims(c.token, c.typ); ok != c.want {
			t.Errorf("%s as %q: %v, want %v", c.name, c.typ, ok, c.want)
		}
	}
}

var (
	sessionClaims = jwt.MapClaims{"iss": "family-hub", "sub": "7", "ver": 3, "exp": noon.Unix() + 300,
		"typ": "session", "jti": "x"}
	manageClaims = jwt.MapClaims{"iss": "family-hub", "sub": "7", "ver": 3, "exp": noon.Unix() + 300,
		"typ": "manage", "sid": "x"}
)

// changed is the claims with these set; nil leaves one out.
func changed(claims, set jwt.MapClaims) jwt.MapClaims {
	out := maps.Clone(claims)
	for name, value := range set {
		if value == nil {
			delete(out, name)
		} else {
			out[name] = value
		}
	}
	return out
}

func signedAs(t *testing.T, method jwt.SigningMethod, key any, header map[string]any, claims jwt.Claims) string {
	t.Helper()
	token := jwt.NewWithClaims(method, claims)
	maps.Copy(token.Header, header)
	out, err := token.SignedString(key)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func signed(t *testing.T, key *keys.Key, claims jwt.Claims) string {
	t.Helper()
	return signedAs(t, jwt.SigningMethodEdDSA, key.Private, map[string]any{"kid": key.ID}, claims)
}

const plainClaims = `{"iss":"family-hub","sub":"7","ver":3,"exp":9999999999,"typ":"session","jti":"x"}`

func TestTokensAreRefused(t *testing.T) {
	key := publicTestKey(t)
	tokens := auth.NewTokens(key, at(noon))
	good := signed(t, key, sessionClaims)
	if c, ok := tokens.Claims(good, "session"); !ok || c.Subject != "7" || c.Version != 3 {
		t.Fatalf("the token the others are made from: %+v %v", c, ok)
	}
	if _, ok := tokens.Claims(signedClaims(t, key, plainClaims), "session"); !ok {
		t.Fatal("signedClaims makes no valid token")
	}
	with := func(set jwt.MapClaims) string { return signed(t, key, changed(sessionClaims, set)) }
	withHeader := func(header map[string]any) string {
		return signedAs(t, jwt.SigningMethodEdDSA, key.Private, header, sessionClaims)
	}
	public := key.Private.Public().(ed25519.PublicKey)
	der, err := x509.MarshalPKIXPublicKey(public)
	if err != nil {
		t.Fatal(err)
	}
	publicPEM := pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der})
	parts := strings.Split(good, ".")
	manageParts := strings.Split(signed(t, key, manageClaims), ".")

	for name, token := range map[string]string{
		"alg none":                signedAs(t, jwt.SigningMethodNone, jwt.UnsafeAllowNoneSignatureType, nil, sessionClaims),
		"alg HS256, raw key":      signedAs(t, jwt.SigningMethodHS256, []byte(public), nil, sessionClaims),
		"alg HS256, PEM key":      signedAs(t, jwt.SigningMethodHS256, publicPEM, nil, sessionClaims),
		"alg none, signed":        withHeader(map[string]any{"alg": "none"}),
		"alg in small letters":    withHeader(map[string]any{"alg": "eddsa"}),
		"alg a list":              withHeader(map[string]any{"alg": []string{"EdDSA"}}),
		"a critical header":       withHeader(map[string]any{"crit": []string{"new"}}),
		"the payload elsewhere":   withHeader(map[string]any{"b64": false}),
		"kid as a number":         withHeader(map[string]any{"kid": 1}),
		"another key":             signed(t, newKey(t, t.TempDir()), sessionClaims),
		"no signature":            parts[0] + "." + parts[1] + ".",
		"another's signature":     parts[0] + "." + parts[1] + "." + manageParts[2],
		"another's claims":        parts[0] + "." + manageParts[1] + "." + parts[2],
		"two parts":               parts[0] + "." + parts[1],
		"four parts":              good + "." + parts[2],
		"a line break in it":      good[:len(good)-4] + "\n" + good[len(good)-4:],
		"a space before":          " " + good,
		"empty":                   "",
		"no token":                "x",
		"claims are a list":       signedClaims(t, key, `[]`),
		"claims are null":         signedClaims(t, key, `null`),
		"more after the claims":   signedClaims(t, key, plainClaims+"{}"),
		"another issuer":          with(jwt.MapClaims{"iss": "other"}),
		"no issuer":               with(jwt.MapClaims{"iss": nil}),
		"issuers as a list":       with(jwt.MapClaims{"iss": []string{"family-hub"}}),
		"no exp":                  with(jwt.MapClaims{"exp": nil}),
		"expired":                 with(jwt.MapClaims{"exp": noon.Unix() - 1}),
		"expires now":             with(jwt.MapClaims{"exp": noon.Unix()}),
		"exp as text":             with(jwt.MapClaims{"exp": "9999999999"}),
		"exp beyond all times":    with(jwt.MapClaims{"exp": 1e300}),
		"exp null":                with(jwt.MapClaims{"exp": json.RawMessage("null")}),
		"issued later":            with(jwt.MapClaims{"iat": noon.Unix() + 1}),
		"iat as text":             with(jwt.MapClaims{"iat": "x"}),
		"iat null":                with(jwt.MapClaims{"iat": json.RawMessage("null")}),
		"iat beyond all times":    with(jwt.MapClaims{"iat": 1e300}),
		"valid later":             with(jwt.MapClaims{"nbf": noon.Unix() + 1}),
		"nbf as text":             with(jwt.MapClaims{"nbf": "x"}),
		"nbf beyond all times":    with(jwt.MapClaims{"nbf": 1e300}),
		"for somebody else (aud)": with(jwt.MapClaims{"aud": "other"}),
		"sub as a number":         with(jwt.MapClaims{"sub": 7}),
		"no sub":                  with(jwt.MapClaims{"sub": nil}),
		"no ver":                  with(jwt.MapClaims{"ver": nil}),
		"ver as text":             with(jwt.MapClaims{"ver": "3"}),
		"half a ver":              with(jwt.MapClaims{"ver": 3.5}),
		"no jti":                  with(jwt.MapClaims{"jti": nil}),
		"an empty jti":            with(jwt.MapClaims{"jti": ""}),
		"jti as a number":         with(jwt.MapClaims{"jti": 1}),
		"no typ":                  with(jwt.MapClaims{"typ": nil}),
		"typ as a list":           with(jwt.MapClaims{"typ": []string{"session"}}),
	} {
		if c, ok := tokens.Claims(token, "session"); ok || c != (auth.Claims{}) {
			t.Errorf("%s: %+v %v, want no claims", name, c, ok)
		}
	}
	for name, set := range map[string]jwt.MapClaims{
		"no sid": {"sid": nil}, "sid as a number": {"sid": 1},
	} {
		if c, ok := tokens.Claims(signed(t, key, changed(manageClaims, set)), "manage"); ok {
			t.Errorf("manage, %s: %+v, want no claims", name, c)
		}
	}
	// What PyJWT lets through as well
	for name, set := range map[string]jwt.MapClaims{
		"issued now": {"iat": noon.Unix()}, "valid from now": {"nbf": noon.Unix()}, "a second left": {"exp": noon.Unix() + 1},
	} {
		if _, ok := tokens.Claims(with(set), "session"); !ok {
			t.Errorf("%s: no claims", name)
		}
	}
}

// signedClaims is a token with a valid signature over this text as its claims, also one that is no JSON object.
func signedClaims(t *testing.T, key *keys.Key, claims string) string {
	t.Helper()
	header, _, _ := strings.Cut(signed(t, key, sessionClaims), ".")
	text := header + "." + base64.RawURLEncoding.EncodeToString([]byte(claims))
	return text + "." + base64.RawURLEncoding.EncodeToString(ed25519.Sign(key.Private, []byte(text)))
}

func TestALoginEndsAfter30Days(t *testing.T) {
	key := publicTestKey(t)
	session, _ := issue(t, auth.NewTokens(key, at(noon)), "")
	for after, want := range map[time.Duration]bool{
		30*24*time.Hour - time.Second: true,
		30 * 24 * time.Hour:           false,
	} {
		c, ok := auth.NewTokens(key, at(noon.Add(after))).Claims(session, "session")
		if ok != want {
			t.Errorf("after %s: %v, want %v", after, ok, want)
		}
		if ok && !c.Expires.Equal(noon.Add(30*24*time.Hour)) {
			t.Errorf("expires %s", c.Expires)
		}
	}
}
