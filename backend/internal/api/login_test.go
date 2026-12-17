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
	"github.com/frankandreas/family-hub/backend/internal/db"
)

func TestLoginSetsTheCookie(t *testing.T) {
	w := apitest.New(t, map[string]string{"COOKIE_DOMAIN": "local.example.ch"})
	got := w.Login(apitest.Admin)
	header := got.SetCookie(auth.SessionCookie)
	for _, part := range []string{"HttpOnly", "SameSite=Lax", "Domain=local.example.ch", "Max-Age=2592000"} {
		if !strings.Contains(header, part) {
			t.Errorf("%s: no %s", header, part)
		}
	}
	// Tests talk plain http (COOKIE_INSECURE=1); on the NAS the cookie is Secure
	if strings.Contains(header, "Secure") {
		t.Error(header)
	}
	if body, me := got.JSON(), w.Get("/api/me").JSON(); !reflect.DeepEqual(body, me) {
		t.Errorf("%v, want the person as in /api/me: %v", body, me)
	}
	w = apitest.New(t, map[string]string{"COOKIE_INSECURE": ""})
	for name, cookie := range w.Login(apitest.Admin).Cookies() {
		if !cookie.Secure {
			t.Errorf("%s isn't Secure", name)
		}
	}
}

func TestManageCookieFlags(t *testing.T) {
	w := apitest.New(t, map[string]string{"COOKIE_DOMAIN": "local.example.ch"})
	header := w.Login(apitest.Admin).SetCookie(auth.ManageCookie)
	if strings.Contains(header, "Domain=") {
		t.Error(header)
	}
	for _, part := range []string{"HttpOnly", "SameSite=Strict", "Path=/api"} {
		if !strings.Contains(header, part) {
			t.Errorf("%s: no %s", header, part)
		}
	}
}

// Over https the manage cookie is __Host-hub_manage, which another app on the family's domain can't set; one under the
// old name, planted or from before, is never read, and the hub deletes it. Such a browser logs in again to manage.
func TestTheManageCookieIsTheHubsOwn(t *testing.T) {
	w := apitest.New(t, map[string]string{"COOKIE_DOMAIN": "local.example.ch", "COOKIE_INSECURE": ""})
	got := w.Login(apitest.Admin)
	manage := got.Cookies()["__Host-hub_manage"]
	if manage == nil || manage.Path != "/" || manage.Domain != "" || !manage.Secure {
		t.Fatalf("%v, want a __Host- cookie", got.Header["Set-Cookie"])
	}
	if old := got.Cookies()[auth.ManageCookie]; old == nil || old.MaxAge >= 0 || old.Path != "/api" {
		t.Errorf("%v, want the old name deleted", old)
	}
	w.Get("/api/people").Want(200, "")
	w.SetCookie("__Host-hub_manage", "")
	w.SetCookie(auth.ManageCookie, manage.Value)
	w.Get("/api/people").Want(403, "login_again")
	// One login and it manages again
	w.Login(apitest.Admin)
	w.Get("/api/people").Want(200, "")
	if w.Cookie(auth.ManageCookie) != "" {
		t.Error("the old cookie stayed")
	}
	// Logging out clears both names
	cleared := w.Call("POST", "/api/logout", nil).Cookies()
	for _, name := range []string{auth.SessionCookie, "__Host-hub_manage", auth.ManageCookie} {
		if c := cleared[name]; c == nil || c.MaxAge >= 0 {
			t.Errorf("%s: %v, want it cleared", name, c)
		}
	}
}

func TestInactivePersonCantLogIn(t *testing.T) {
	w := apitest.New(t, nil)
	w.AddPerson(apitest.Person{Name: "Lena", Inactive: true})
	w.TryLogin("Lena", apitest.PersonPIN).Want(401, "wrong_name_or_pin")
	w.TryLogin("Nobody", apitest.PersonPIN).Want(401, "wrong_name_or_pin")
}

// Deactivated while the PIN was checked
func TestAPersonDeactivatedDuringTheCheckCantLogIn(t *testing.T) {
	w := apitest.New(t, nil)
	w.AddPerson(apitest.Person{Name: "Lena"})
	verify := w.Pins.Verify
	w.Pins.Verify = func(pin, hash string) bool {
		w.Exec("UPDATE people SET active = 0 WHERE name = 'Lena'")
		return verify(pin, hash)
	}
	got := w.TryLogin("Lena", apitest.PersonPIN)
	if got.Want(401, "wrong_name_or_pin"); got.Header["Set-Cookie"] != nil {
		t.Errorf("cookies %q", got.Header["Set-Cookie"])
	}
}

func TestNamesOnTheLoginScreen(t *testing.T) {
	w := apitest.New(t, nil)
	w.AddPerson(apitest.Person{Name: "Weiß"})
	w.AddPerson(apitest.Person{Name: "Zoë 🌸"})
	for typed, name := range map[string]string{
		"Weiß": "Weiß", "WEISS": "Weiß", " weiß ": "Weiß", "zoë 🌸": "Zoë 🌸",
	} {
		if got := w.Device().Login(typed).JSON()["name"]; got != name {
			t.Errorf("%q logs in %v, want %s", typed, got, name)
		}
	}
}

func TestWhatALoginTakes(t *testing.T) {
	w := apitest.New(t, nil)
	for _, c := range []struct {
		body string
		loc  string
	}{
		{`{"name": "Admin"}`, "pin"},
		{`{"pin": "1234"}`, "name"},
		{`{"name": "Admin", "PIN": "9876"}`, "pin"},
		{`{"name": "", "pin": "9876"}`, "name"},
		{`{"name": "` + strings.Repeat("ß", 51) + `", "pin": "9876"}`, "name"},
		{`{"name": "Admin", "pin": 9876}`, "pin"},
		{`{"name": "Admin", "pin": "98765"}`, "pin"},
		{`{"name": "Admin", "pin": "9876\n"}`, "pin"},
		{`{"name": "Admin", "pin": "٩٨٧٦"}`, "pin"},
	} {
		got := w.Call("POST", "/api/login", c.body)
		var answer struct{ Detail []struct{ Loc []any } }
		got.Decode(&answer)
		if got.Status != 422 || len(answer.Detail) != 1 ||
			!reflect.DeepEqual(answer.Detail[0].Loc, []any{"body", c.loc}) {
			t.Errorf("%s: %d %s, want 422 for %s", c.body, got.Status, got.Body, c.loc)
		}
		if strings.Contains(string(got.Body), "9876") || strings.Contains(w.Logs(), "9876") {
			t.Errorf("%s: the PIN is in %s or %q", c.body, got.Body, w.Logs())
		}
	}
	// 50 characters, not bytes; and what it doesn't know is ignored
	w.TryLogin(strings.Repeat("ß", 50), "1234").Want(401, "wrong_name_or_pin")
	w.Call("POST", "/api/login", `{"name": "Admin", "pin": "1234", "remember": true}`).Want(200, "")
}

func TestOwnPINChangeKeepsManaging(t *testing.T) {
	w := apitest.New(t, nil)
	other := w.Device()
	w.Login(apitest.Admin)
	other.Login(apitest.Admin)
	got := w.Call("PUT", "/api/me/pin", map[string]string{"old_pin": apitest.AdminPIN, "pin": "1357"})
	if got.Want(200, ""); got.JSON()["ok"] != true {
		t.Errorf("%s", got.Body)
	}
	w.Get("/api/people").Want(200, "")
	// Other devices are logged out
	other.Get("/api/me").Want(401, "not_logged_in")
	w.Device().TryLogin(apitest.Admin, apitest.AdminPIN).Want(401, "wrong_name_or_pin")
	w.Device().Login(apitest.Admin, "1357")
}

// Go's JSON takes a key in other letters for the property, and so does Huma's validation: to both it must be unknown, as
// in Python.
func TestAKeyInOtherLettersIsUnknown(t *testing.T) {
	for _, body := range []string{
		`{"old_pin": "1234", "pin": "1357", "PIN": "abc"}`,
		`{"PIN": "abc", "old_pin": "1234", "pin": "1357"}`,
		`{"old_pin": "1234", "pin": "1357", "OLD_PIN": "0000"}`,
		// Of two with the exact name the last counts
		`{"old_pin": "1234", "pin": "abc", "pin": "1357"}`,
	} {
		w := apitest.New(t, nil)
		w.Login(apitest.Admin)
		w.Call("PUT", "/api/me/pin", body).Want(200, "")
		if got := w.Device().TryLogin(apitest.Admin, "1357"); got.Status != 200 {
			t.Errorf("%s: the PIN isn't 1357: %d %s", body, got.Status, got.Body)
		}
	}
	w := apitest.New(t, nil)
	w.AddPerson(apitest.Person{Name: "Lena", PIN: apitest.AdminPIN})
	for _, body := range []string{
		`{"name": "Admin", "pin": "1234", "NAME": "Lena"}`,
		`{"NAME": "Lena", "name": "Admin", "pin": "1234"}`,
		`{"name": "Lena", "name": "Admin", "pin": "1234"}`,
	} {
		if got := w.Call("POST", "/api/login", body); got.Status != 200 || got.JSON()["name"] != apitest.Admin {
			t.Errorf("%s: %d %s, want the Admin", body, got.Status, got.Body)
		}
	}
	w.Call("POST", "/api/login", `{"name": "Admin", "pin": "1234", "pin": "abc"}`).Want(422, "")
}

// Logging out ends this login for real, in the hub and every app; logging out everywhere ends them all

func wantCleared(t *testing.T, w *apitest.World, got *apitest.Response) {
	t.Helper()
	if got.Want(200, ""); got.JSON()["ok"] != true {
		t.Errorf("%s", got.Body)
	}
	cookies := got.Cookies()
	for _, name := range []string{auth.SessionCookie, auth.ManageCookie} {
		if c := cookies[name]; c == nil || c.Value != "" || c.MaxAge >= 0 || w.Cookie(name) != "" {
			t.Errorf("%s: %v, want it cleared", name, c)
		}
	}
	// The browser stays known
	if cookies[auth.DeviceCookie] != nil || w.Cookie(auth.DeviceCookie) == "" {
		t.Error("the device cookie changed")
	}
}

// With test_logout_clears_both_cookies. Hub hardening (spec 2026-10-30)
func TestLogoutClearsTheCookie(t *testing.T) {
	w := apitest.New(t, map[string]string{"COOKIE_DOMAIN": "local.example.ch"})
	w.Login(apitest.Admin)
	wantCleared(t, w, w.Call("POST", "/api/logout", nil))
	w.Get("/api/me").Want(401, "not_logged_in")
	// Nobody is logged in any more: no error
	wantCleared(t, w, w.Call("POST", "/api/logout", nil))
}

// Hub hardening (spec 2026-10-30)
func TestLogoutEndsThisLoginOnly(t *testing.T) {
	w := apitest.New(t, nil)
	other := w.Device()
	w.Login(apitest.Admin)
	other.Login(apitest.Admin)
	token := w.Cookie(auth.SessionCookie)
	w.Call("POST", "/api/logout", nil).Want(200, "")
	if _, ok, err := w.Auth.PersonForToken(t.Context(), token); ok || err != nil {
		t.Errorf("%v %v, want no login", ok, err)
	}
	other.Get("/api/me").Want(200, "")
}

// Hub hardening (spec 2026-10-30)
func TestEndedLoginsAreCleanedUp(t *testing.T) {
	w := apitest.New(t, nil)
	old := strings.Repeat("0", 32)
	w.Exec("INSERT INTO ended_logins (jti, expires_at) VALUES (?, ?)", old, db.Time{Time: w.Now().Add(-24 * time.Hour)})
	w.Login(apitest.Admin)
	w.Call("POST", "/api/logout", nil).Want(200, "")
	var all, left int
	if err := w.DB.QueryRow("SELECT count(*), sum(jti = ?) FROM ended_logins", old).Scan(&all, &left); err != nil {
		t.Fatal(err)
	}
	if all != 1 || left != 0 {
		t.Errorf("%d ended logins, %d of them old; want only the new one", all, left)
	}
}

func TestLogoutEverywhereEndsOlderLogins(t *testing.T) {
	w := apitest.New(t, nil)
	w.AddPerson(apitest.Person{Name: "Lena"})
	other, lena := w.Device(), w.Device()
	w.Login(apitest.Admin)
	other.Login(apitest.Admin)
	lena.Login("Lena")
	old := w.Cookie(auth.SessionCookie)
	wantCleared(t, w, w.Call("POST", "/api/logout-everywhere", nil))
	w.SetCookie(auth.SessionCookie, old)
	w.Get("/api/me").Want(401, "not_logged_in")
	other.Get("/api/me").Want(401, "not_logged_in")
	lena.Get("/api/me").Want(200, "")
}

func TestDeactivatedEndsLogins(t *testing.T) {
	w := apitest.New(t, nil)
	w.AddPerson(apitest.Person{Name: "Lena"})
	w.Login("Lena")
	w.Exec("UPDATE people SET active = 0 WHERE name = 'Lena'")
	w.Get("/api/me").Want(401, "not_logged_in")
}

func TestALogoutThatFailsSaysSo(t *testing.T) {
	for _, c := range []struct{ path, broken string }{
		{"/api/logout", "CREATE TRIGGER broken BEFORE INSERT ON ended_logins BEGIN SELECT RAISE(ABORT, 'disk full'); END"},
		{"/api/logout-everywhere", "CREATE TRIGGER broken BEFORE UPDATE ON people BEGIN SELECT RAISE(ABORT, 'disk full'); END"},
	} {
		w := apitest.New(t, nil)
		w.Login(apitest.Admin)
		w.Exec(c.broken)
		got := w.Call("POST", c.path, nil)
		if got.Want(500, "unexpected error occurred"); got.Header["Set-Cookie"] != nil {
			t.Errorf("%s: cookies %q", c.path, got.Header["Set-Cookie"])
		}
	}
}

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

func TestThroughTheTunnelNoPINLoginAndNoCookie(t *testing.T) {
	w := apitest.New(t, nil)
	login := map[string]string{"name": apitest.Admin, "pin": apitest.AdminPIN}
	w.Call("POST", "/api/login", login, apitest.Tunnel).Want(403, "login_at_home_only")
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
// a change
func TestChangesNeedTheAppHeader(t *testing.T) {
	w := apitest.New(t, nil)
	api.AddTestRoutes(w.Handler)
	w.Login(apitest.Admin)
	change := func(headers ...apitest.Headers) *apitest.Response {
		return w.Call("POST", "/api/_test/person", map[string]string{"name": "x"}, headers...)
	}
	change(apitest.NoAppHeader).Want(403, "csrf")
	change().Want(200, "")
	w.Call("POST", "/api/logout-everywhere", nil, apitest.NoAppHeader).Want(403, "csrf")
	login := map[string]string{"name": apitest.Admin, "pin": apitest.AdminPIN}
	w.Call("POST", "/api/login", login, apitest.NoAppHeader).Want(403, "csrf")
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
	session, manage := cookies[auth.SessionCookie], cookies[auth.HostPrefix+auth.ManageCookie]
	if session == nil || manage == nil {
		t.Fatalf("renewed only %v", cookies)
	}
	if session.Domain != "local.example.ch" || !session.Secure || manage.Domain != "" || manage.Path != "/" {
		t.Errorf("cookies %s; %s", session, manage)
	}
	s, m := claims(t, w, session.Value, "session"), claims(t, w, manage.Value, "manage")
	if want := now.Add(30 * 24 * time.Hour); !s.Expires.Equal(want) || !m.Expires.Equal(want) {
		t.Errorf("until %s and %s, want %s", s.Expires, m.Expires, want)
	}
	if s.JTI != jti || m.SID != jti {
		t.Errorf("the login %s became %s and %s", jti, s.JTI, m.SID)
	}
	// Still one login: it manages, and logging out ends every copy of it
	if w.Cookie(auth.SessionCookie) != session.Value {
		t.Fatal("the browser didn't take the cookie")
	}
	w.Get("/api/people").Want(200, "")
	w.Call("POST", "/api/logout", nil).Want(200, "")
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
	old := w.Cookie(auth.SessionCookie)
	w.Call("POST", "/api/logout", nil).Want(200, "")
	w.SetCookie(auth.SessionCookie, old)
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
