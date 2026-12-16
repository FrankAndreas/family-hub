package api_test

import (
	"crypto/ed25519"
	"encoding/base64"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"

	"github.com/frankandreas/family-hub/backend/internal/api"
	"github.com/frankandreas/family-hub/backend/internal/apitest"
	"github.com/frankandreas/family-hub/backend/internal/auth"
)

func TestMeAfterLogin(t *testing.T) {
	w := apitest.New(t, nil)
	w.Get("/api/me").Want(401, "not_logged_in")
	w.Login(apitest.Admin)
	want := map[string]any{
		"id": 1.0, "name": "Admin", "email": nil, "email_pending": nil, "role": "PARENT", "active": true, "color": nil,
		"language": "de", "language_chosen": false, "theme": "aurora", "at_home": true, "can_edit": true,
	}
	if got := w.Get("/api/me").JSON(); !reflect.DeepEqual(got, want) {
		t.Errorf("%v\nwant %v", got, want)
	}
}

func TestMeWithEverythingChosenFromOutside(t *testing.T) {
	w := apitest.New(t, apitest.Access)
	lena := w.AddPerson(apitest.Person{Name: "Lena", Email: "lena@example.ch", Color: "#f59e0b"})
	w.Exec("UPDATE people SET language = 'en', theme = 'pastel', email_pending = 'new@example.ch' WHERE id = ?", lena.ID)
	outside := apitest.Outside(w.CloudflareToken("lena@example.ch"))
	want := map[string]any{
		"id": 2.0, "name": "Lena", "email": "lena@example.ch", "email_pending": "new@example.ch", "role": "CHILD",
		"active": true, "color": "#f59e0b", "language": "en", "language_chosen": true, "theme": "pastel",
		"at_home": false, "can_edit": true,
	}
	if got := w.Get("/api/me", outside).JSON(); !reflect.DeepEqual(got, want) {
		t.Errorf("%v\nwant %v", got, want)
	}
	// A look that is no longer known
	w.Exec("UPDATE people SET theme = 'gone' WHERE id = ?", lena.ID)
	if got := w.Get("/api/me", outside).JSON()["theme"]; got != "aurora" {
		t.Errorf("theme %v", got)
	}
}

// The PIN login itself: with the login route
func TestThroughTheTunnelNoPINLoginAndNoCookie(t *testing.T) {
	w := apitest.New(t, nil)
	w.Login(apitest.Admin)
	// A home cookie sent to an outside address counts for nothing
	w.Get("/api/me", apitest.Tunnel).Want(401, "not_logged_in")
	w.Get("/api/people/public", apitest.Tunnel).Want(403, "login_at_home_only")
}

func TestNamesForTheLoginScreen(t *testing.T) {
	w := apitest.New(t, nil)
	// By name, whatever its case
	w.AddPerson(apitest.Person{Name: "lena", Color: "#f59e0b"})
	w.AddPerson(apitest.Person{Name: "Tim", Inactive: true})
	w.AddPerson(apitest.Person{Name: "Ben"})
	var got []map[string]any
	w.Get("/api/people/public").Decode(&got)
	want := []map[string]any{
		{"name": "Admin", "color": nil}, {"name": "Ben", "color": nil}, {"name": "lena", "color": "#f59e0b"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("%v, want %v", got, want)
	}
	w.Exec("UPDATE people SET active = 0")
	if got := string(w.Get("/api/people/public").Body); strings.TrimSpace(got) != "[]" {
		t.Errorf("nobody is active: %s, want []", got)
	}
}

func TestConfigForTheLoginScreen(t *testing.T) {
	for _, c := range []struct {
		env  map[string]string
		want map[string]any
	}{
		{nil, map[string]any{"default_language": "de", "mails": false}},
		{map[string]string{
			"DEFAULT_LANGUAGE": "en", "RESEND_API_KEY": "key", "MAIL_FROM": "hub@example.org",
			"HUB_PUBLIC_URL": "https://home.local.example.ch",
		}, map[string]any{"default_language": "en", "mails": true}},
	} {
		if got := apitest.New(t, c.env).Get("/api/config").JSON(); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%v, want %v", got, c.want)
		}
	}
}

// Security review 2026-10-30, finding 4: any page on the family's domain could make a browser send the hub cookie with
// a change. The login's and logout's own routes: with them
func TestChangesNeedTheAppHeader(t *testing.T) {
	w := apitest.New(t, nil)
	api.AddTestRoutes(w.Handler)
	w.Login(apitest.Admin)
	change := func(headers ...apitest.Headers) *apitest.Response {
		return w.Call("POST", "/api/_test/person", map[string]string{"name": "x"}, headers...)
	}
	change(apitest.NoAppHeader).Want(403, "csrf")
	change().Want(200, "")
	// Reading needs no header, and the login still counts
	w.Get("/api/me", apitest.NoAppHeader).Want(200, "")
	// Nor does an address that isn't there tell about it
	w.Call("POST", "/api/nope", nil, apitest.NoAppHeader).Want(404, "Not Found")
}

// A login in use doesn't run out (functional review 2026-11-07): the hub's page renews it once it is a day old

func claims(t *testing.T, w *apitest.World, token, typ string) auth.Claims {
	t.Helper()
	found, ok := auth.NewTokens(w.Key, w.Now).Claims(token, typ)
	if !ok {
		t.Fatalf("no %s token: %q", typ, token)
	}
	return found
}

func TestAFreshLoginIsntRenewed(t *testing.T) {
	w := apitest.New(t, nil)
	start := time.Now().Truncate(time.Second)
	w.SetNow(start)
	w.Login(apitest.Admin)
	for _, after := range []time.Duration{0, 24*time.Hour - time.Second} {
		w.SetNow(start.Add(after))
		if got := w.Get("/api/me").Header["Set-Cookie"]; got != nil {
			t.Errorf("after %s: %q", after, got)
		}
	}
	w.SetNow(start.Add(24 * time.Hour))
	if got := w.Get("/api/me").Cookies(); len(got) != 2 {
		t.Errorf("after a day: %v", got)
	}
}

func TestALoginInUseIsRenewed(t *testing.T) {
	w := apitest.New(t, map[string]string{"COOKIE_DOMAIN": "local.example.ch", "COOKIE_INSECURE": ""})
	start := time.Now().Truncate(time.Second)
	w.SetNow(start)
	w.Login(apitest.Admin)
	old := w.Cookie(auth.SessionCookie)
	jti := claims(t, w, old, "session").JTI
	now := start.Add(2 * 24 * time.Hour)
	w.SetNow(now)
	cookies := w.Get("/api/me").Cookies()
	session, manage := cookies[auth.SessionCookie], cookies[auth.ManageCookie]
	if session == nil || manage == nil {
		t.Fatalf("renewed only %v", cookies)
	}
	if session.Domain != "local.example.ch" || !session.Secure || manage.Domain != "" || manage.Path != "/api" {
		t.Errorf("cookies %s; %s", session, manage)
	}
	s, m := claims(t, w, session.Value, "session"), claims(t, w, manage.Value, "manage")
	if want := now.Add(30 * 24 * time.Hour); !s.Expires.Equal(want) || !m.Expires.Equal(want) {
		t.Errorf("until %s and %s, want %s", s.Expires, m.Expires, want)
	}
	if s.JTI != jti || m.SID != jti {
		t.Errorf("the login %s became %s and %s", jti, s.JTI, m.SID)
	}
	// Still one login: ending it ends every copy of it
	if w.Cookie(auth.SessionCookie) != session.Value {
		t.Fatal("the browser didn't take the cookie")
	}
	w.Get("/api/me").Want(200, "")
	if err := w.Auth.EndLogin(t.Context(), session.Value); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := w.Auth.PersonForToken(t.Context(), old); ok || err != nil {
		t.Errorf("the older copy: %v %v, want no login", ok, err)
	}
}

func TestOnlyTheLoginsOwnManageCookieIsRenewed(t *testing.T) {
	w := apitest.New(t, nil)
	lena := w.AddPerson(apitest.Person{Name: "Lena"})
	start := time.Now()
	other := w.Device()
	for name, manage := range map[string]func(jti string) string{
		"another login's": func(string) string { other.Login(apitest.Admin); return other.Cookie(auth.ManageCookie) },
		"another person's": func(jti string) string {
			_, manage, err := auth.NewTokens(w.Key, w.Now).Issue(lena.ID, 0, jti)
			if err != nil {
				t.Fatal(err)
			}
			return manage
		},
		"none": func(string) string { return "" },
	} {
		w.SetNow(start)
		w.Login(apitest.Admin)
		w.SetCookie(auth.ManageCookie, manage(claims(t, w, w.Cookie(auth.SessionCookie), "session").JTI))
		w.SetNow(start.Add(2 * 24 * time.Hour))
		cookies := w.Get("/api/me").Cookies()
		if cookies[auth.SessionCookie] == nil || cookies[auth.ManageCookie] != nil {
			t.Errorf("%s: renewed %v, want only the session", name, cookies)
		}
	}
}

func TestAnEndedLoginIsntRenewed(t *testing.T) {
	w := apitest.New(t, nil)
	start := time.Now()
	w.SetNow(start)
	w.Login(apitest.Admin)
	w.SetNow(start.Add(2 * 24 * time.Hour))
	if err := w.Auth.EndLogin(t.Context(), w.Cookie(auth.SessionCookie)); err != nil {
		t.Fatal(err)
	}
	got := w.Get("/api/me")
	if got.Want(401, "not_logged_in"); got.Header["Set-Cookie"] != nil {
		t.Errorf("cookies %q", got.Header["Set-Cookie"])
	}
}

// Outside there is no hub login to renew, also when the browser sends one.
func TestNothingIsRenewedFromOutside(t *testing.T) {
	w := apitest.New(t, apitest.Access)
	w.AddPerson(apitest.Person{Name: "Mama", Parent: true, Email: "mama@example.ch"})
	start := time.Now()
	w.SetNow(start)
	w.Login("Mama")
	w.SetNow(start.Add(2 * 24 * time.Hour))
	got := w.Get("/api/me", apitest.Outside(w.CloudflareToken("mama@example.ch")))
	if got.Want(200, ""); got.Header["Set-Cookie"] != nil {
		t.Errorf("cookies %q", got.Header["Set-Cookie"])
	}
}

// Hub hardening (spec 2026-10-30)
func TestOldTokenWithoutJTIIsInvalid(t *testing.T) {
	w := apitest.New(t, nil)
	old := jwt.MapClaims{"iss": "family-hub", "sub": "1", "ver": 0, "exp": w.Now().Add(24 * time.Hour).Unix()}
	for _, typ := range []any{nil, "session"} {
		if typ != nil {
			old["typ"] = typ
		}
		w.SetCookie(auth.SessionCookie, apitest.Sign(t, jwt.SigningMethodEdDSA, w.Key.Private, w.Key.ID, old))
		w.Get("/api/me").Want(401, "not_logged_in")
	}
}

func TestJWKSVerifiesAHubToken(t *testing.T) {
	w := apitest.New(t, nil)
	w.Login(apitest.Admin)
	found := w.Get("/api/keys")
	if other := w.Get("/.well-known/jwks.json"); !reflect.DeepEqual(other.JSON(), found.JSON()) {
		t.Errorf("%s and %s", found.Body, other.Body)
	}
	var jwks struct{ Keys []map[string]string }
	found.Decode(&jwks)
	if len(jwks.Keys) != 1 {
		t.Fatalf("%s, want one key", found.Body)
	}
	jwk := jwks.Keys[0]
	if jwk["kty"] != "OKP" || jwk["crv"] != "Ed25519" || jwk["alg"] != "EdDSA" {
		t.Errorf("%v", jwk)
	}
	public, err := base64.RawURLEncoding.DecodeString(jwk["x"])
	if err != nil {
		t.Fatal(err)
	}
	read, err := jwt.Parse(w.Cookie(auth.SessionCookie), func(token *jwt.Token) (any, error) {
		if token.Header["kid"] != jwk["kid"] {
			t.Errorf("kid %v, want %s", token.Header["kid"], jwk["kid"])
		}
		return ed25519.PublicKey(public), nil
	}, jwt.WithValidMethods([]string{"EdDSA"}), jwt.WithIssuer("family-hub"))
	if err != nil {
		t.Fatal(err)
	}
	if sub, _ := read.Claims.GetSubject(); sub != "1" {
		t.Errorf("sub %q", sub)
	}
}
