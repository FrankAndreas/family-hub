package api_test

import (
	"crypto/ed25519"
	"database/sql"
	"fmt"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"

	"github.com/frankandreas/family-hub/backend/internal/apitest"
	"github.com/frankandreas/family-hub/backend/internal/auth"
	"github.com/frankandreas/family-hub/backend/internal/db"
	"github.com/frankandreas/family-hub/backend/internal/db/q"
)

// Apps ask /api/session whether a login still counts, and whether the app is the person's; and they pull their people
// from the hub: everyone with access to the app (spec 2026-10-30, part A). A comment above a test names the review it
// came from, if any.

// sessionToken is a new hub login of the person.
func sessionToken(t *testing.T, w *apitest.World, p q.Person) string {
	t.Helper()
	session, _, err := auth.NewTokens(w.Key, w.Now).Issue(p.ID, p.TokenVersion, "")
	if err != nil {
		t.Fatal(err)
	}
	return session
}

// bearer is how an app passes on a hub login.
func bearer(token string) apitest.Headers { return apitest.Headers{"Authorization": "Bearer " + token} }

func both(a, b apitest.Headers) apitest.Headers {
	out := apitest.Headers{}
	for _, headers := range []apitest.Headers{a, b} {
		for name, value := range headers {
			out[name] = value
		}
	}
	return out
}

// wantRaw compares the JSON as it is sent: whether a field is left out or null is part of what the apps rely on.
func wantRaw(t *testing.T, got *apitest.Response, want string) {
	t.Helper()
	if got.Status != 200 || string(got.Body) != want+"\n" {
		t.Errorf("%d %swant %s", got.Status, got.Body, want)
	}
}

const invalid = `{"valid":false,"person":null}`

func TestSessionForApps(t *testing.T) {
	w := apitest.New(t, nil)
	lena := w.AddPerson(apitest.Person{Name: "Lena", Email: "lena@example.ch", Color: "#f59e0b"})
	want := `{"valid":true,"person":{"id":2,"name":"Lena","role":"CHILD","color":"#f59e0b","language":"de","theme":"aurora"},"renew":false}`
	wantRaw(t, w.Get("/api/session", bearer(sessionToken(t, w, lena))), want)
	// The cookie at home counts as well
	w.Login("Lena")
	wantRaw(t, w.Get("/api/session"), want)
	w.Exec("UPDATE people SET color = NULL, language = 'en', theme = 'pastel' WHERE id = 2")
	wantRaw(t, w.Get("/api/session"),
		`{"valid":true,"person":{"id":2,"name":"Lena","role":"CHILD","color":null,"language":"en","theme":"pastel"},"renew":false}`)
}

func TestSessionInvalid(t *testing.T) {
	w := apitest.New(t, nil)
	lena := w.AddPerson(apitest.Person{Name: "Lena"})
	_, other, _ := ed25519.GenerateKey(nil)
	lasting := func(d time.Duration) jwt.MapClaims {
		return jwt.MapClaims{"iss": "family-hub", "sub": "2", "ver": 0, "typ": "session", "jti": "x", "exp": w.Now().Add(d).Unix()}
	}
	sign := func(key any, claims jwt.MapClaims) string {
		return apitest.Sign(t, jwt.SigningMethodEdDSA, key, w.Key.ID, claims)
	}
	if got := w.Get("/api/session", bearer(sign(w.Key.Private, lasting(time.Hour)))).JSON(); got["valid"] != true {
		t.Fatalf("the claims themselves don't do: %v", got)
	}
	for name, bad := range map[string]string{
		"foreign": sign(other, lasting(24*time.Hour)), "expired": sign(w.Key.Private, lasting(-time.Minute)), "none": "nonsense",
	} {
		t.Log(name)
		wantRaw(t, w.Get("/api/session", bearer(bad)), invalid)
		w.Get("/api/apps/budget/people", bearer(bad)).Want(401, "not_logged_in")
	}
	// Logged out everywhere, or no longer active: earlier tokens end
	token := sessionToken(t, w, lena)
	w.Exec("UPDATE people SET token_version = 1 WHERE id = 2")
	wantRaw(t, w.Get("/api/session", bearer(token)), invalid)
	w.Exec("UPDATE people SET token_version = 0, active = 0 WHERE id = 2")
	wantRaw(t, w.Get("/api/session", bearer(token)), invalid)
	wantRaw(t, w.Get("/api/session"), invalid)
	// Also when the app names itself: access isn't there without a login
	wantRaw(t, w.Get("/api/session?app=budget"), invalid)
}

func TestSessionAccessPerApp(t *testing.T) {
	w := apitest.New(t, nil)
	lena := w.AddPerson(apitest.Person{Name: "Lena"})
	tile := w.AddTile(apitest.Tile{Key: "budget"})
	login := bearer(sessionToken(t, w, lena))
	access := func(query string) any {
		t.Helper()
		got := w.Get("/api/session"+query, login).JSON()
		if got["valid"] != true {
			t.Errorf("%s: %v", query, got)
		}
		return got["access"]
	}
	// The login is valid either way; access says whether this app is hers
	if got := access("?app=budget"); got != false {
		t.Errorf("access %v", got)
	}
	w.Exec("INSERT INTO tile_access (tile_id, person_id) VALUES (?, ?)", tile, lena.ID)
	for query, want := range map[string]any{
		"?app=budget": true, "?app=nope": false, "": nil, "?x=1": nil, "?APP=budget": nil,
		// As Python reads a query: the last one counts, and one without a value is asked about, too
		"?app=nope&app=budget": true, "?app=budget&app=nope": false, "?app=": false, "?app": false,
		"?%61pp=b%75dget": true, "?app=%zz": false, "?app=budget;x": false,
	} {
		if got := access(query); got != want {
			t.Errorf("%q: access %v, want %v", query, got, want)
		}
	}
}

// Security review 2026-10-29
func TestSessionThroughTheTunnelIgnoresAHubToken(t *testing.T) {
	w := apitest.New(t, apitest.Access)
	w.Login(apitest.Admin)
	login := bearer(w.Cookie(auth.SessionCookie))
	if got := w.Get("/api/session", login).JSON(); got["valid"] != true {
		t.Errorf("at home: %v", got)
	}
	// The same token from an outside request (the app passes Cf-Connecting-Ip on): only Cloudflare's counts
	wantRaw(t, w.Get("/api/session", both(login, apitest.Tunnel)), invalid)
	wantRaw(t, w.Get("/api/session", apitest.Tunnel), invalid)
}

// At home a Bearer counts alone, whatever the cookie says; what is none leaves the cookie.
func TestABearerCountsAlone(t *testing.T) {
	w := apitest.New(t, nil)
	lena := w.AddPerson(apitest.Person{Name: "Lena"})
	w.AddTile(apitest.Tile{Key: "budget"}, w.Person(apitest.Admin))
	w.Login(apitest.Admin)
	token := sessionToken(t, w, lena)
	for header, want := range map[string]string{
		"Bearer " + token: "Lena", "bearer " + token: "Lena", "BEARER   " + token + " ": "Lena",
		"Bearer nonsense": "", "Bearer " + token + " x": "",
		"": "Admin", "Bearer": "Admin", "Bearer ": "Admin", "Bearer   ": "Admin", "Basic " + token: "Admin",
		token: "Admin", "Bearer\t" + token: "Admin", " Bearer " + token: "Admin",
	} {
		var got struct{ Person *struct{ Name string } }
		w.Get("/api/session", apitest.Headers{"Authorization": header}).Decode(&got)
		name := ""
		if got.Person != nil {
			name = got.Person.Name
		}
		if name != want {
			t.Errorf("%q: %q, want %q", header, name, want)
		}
		status := map[string]int{"Admin": 200, "Lena": 403, "": 401}[want]
		w.Get("/api/apps/budget/people", apitest.Headers{"Authorization": header}).Want(status, "")
	}
}

// Hub hardening (spec 2026-10-30)
func TestManageTokenIsNoSession(t *testing.T) {
	w := apitest.New(t, nil)
	w.Login(apitest.Admin)
	wantRaw(t, w.Device().Get("/api/session", bearer(w.Cookie(auth.ManageCookie))), invalid)
}

func TestAppsPassTheCloudflareTokenToTheSession(t *testing.T) {
	w := apitest.New(t, apitest.Access)
	w.AddPerson(apitest.Person{Name: "Mama", Parent: true, Email: "mama@example.ch"})
	token := w.CloudflareToken("mama@example.ch", jwt.MapClaims{"aud": []string{apitest.CFAppsAud}})
	got := w.Get("/api/session", apitest.Outside(token)).JSON()
	if person, _ := got["person"].(map[string]any); got["valid"] != true || person["name"] != "Mama" {
		t.Errorf("%v", got)
	}
	wantRaw(t, w.Get("/api/session", apitest.Outside(w.CloudflareToken("x@example.ch"))), invalid)
}

// Security review 2026-11-07: without Cf-Connecting-Ip the request didn't come through Cloudflare, so its token may have
// leaked (an app's log); at home only the hub's own login counts.
func TestACloudflareTokenIsNoLoginForAnAppAtHome(t *testing.T) {
	w := apitest.New(t, apitest.Access)
	w.AddTile(apitest.Tile{Key: "budget"}, w.AddPerson(apitest.Person{Name: "Mama", Parent: true, Email: "mama@example.ch"}))
	token := w.CloudflareToken("mama@example.ch")
	for _, atHome := range []apitest.Headers{{auth.CloudflareHeader: token}, bearer(token)} {
		wantRaw(t, w.Get("/api/session", atHome), invalid)
		wantRaw(t, w.Get("/api/session?app=budget", atHome), invalid)
		w.Get("/api/apps/budget/people", atHome).Want(401, "not_logged_in")
	}
}

// App integration review 2026-11-07: the person's address only for an app whose tile allows it, as in the app's people.
// Else every app would learn each address as its owner logs in
func TestTheAddressOnlyForAnAppAllowedToSeeIt(t *testing.T) {
	w := apitest.New(t, nil)
	lena := w.AddPerson(apitest.Person{Name: "Lena", Email: "lena@example.ch"})
	w.AddTile(apitest.Tile{Key: "budget"}, lena)
	login := bearer(sessionToken(t, w, lena))
	email := func(query string) (any, bool) {
		person := w.Get("/api/session"+query, login).JSON()["person"].(map[string]any)
		address, there := person["email"]
		return address, there
	}
	for _, query := range []string{"?app=budget", ""} {
		if got, there := email(query); there {
			t.Errorf("%q: %v", query, got)
		}
	}
	w.Exec("UPDATE tiles SET share_email = 1")
	if got, _ := email("?app=budget"); got != "lena@example.ch" {
		t.Errorf("shared: %v", got)
	}
	for _, query := range []string{"", "?app=nope"} {
		if got, there := email(query); there {
			t.Errorf("%q: %v", query, got)
		}
	}
	// Without a confirmed one it is null, not left out
	w.Exec("UPDATE people SET email = NULL, email_pending = 'new@example.ch' WHERE id = 2")
	wantRaw(t, w.Get("/api/session?app=budget", login), `{"valid":true,"person":{"id":2,"name":"Lena","role":"CHILD",`+
		`"color":null,"language":"de","theme":"aurora","email":null},"access":true,"renew":false}`)
}

// App integration review 2026-11-07: someone who only opens apps never opens the hub, which renews a login (auth.Renew).
// In its last week the session says so, and the app sends the browser through the hub once
func TestALoginInItsLastWeekAsksToBeRenewed(t *testing.T) {
	w := apitest.New(t, nil)
	start := time.Now().Truncate(time.Second)
	w.SetNow(start)
	login := bearer(sessionToken(t, w, w.AddPerson(apitest.Person{Name: "Lena"})))
	w.Login("Lena")
	lastWeek := auth.TokenLifetime - 7*24*time.Hour
	for after, want := range map[time.Duration]bool{0: false, lastWeek: false, lastWeek + time.Second: true} {
		w.SetNow(start.Add(after))
		if got := w.Get("/api/session", login).JSON(); got["renew"] != want {
			t.Errorf("after %s: %v", after, got)
		}
	}
	w.SetNow(start.Add(lastWeek + time.Minute))
	// The browser's own login, as in Python: only what an app passes on is told
	if got := w.Get("/api/session").JSON(); got["valid"] != true || got["renew"] != false {
		t.Errorf("by cookie: %v", got)
	}
	// No longer valid: nothing to renew
	w.Exec("UPDATE people SET token_version = 1 WHERE id = 2")
	wantRaw(t, w.Get("/api/session", login), invalid)
}

func TestCloudflareLoginsAreNotRenewedByTheHub(t *testing.T) {
	w := apitest.New(t, apitest.Access)
	w.AddPerson(apitest.Person{Name: "Mama", Parent: true, Email: "mama@example.ch"})
	if got := w.Get("/api/session", apitest.Outside(w.CloudflareToken("mama@example.ch"))).JSON(); got["renew"] != false {
		t.Errorf("%v", got)
	}
}

// Every app asks on nearly every page: within the hour that writes nothing.
func TestAskingAgainWritesNothing(t *testing.T) {
	w := apitest.New(t, nil)
	start := time.Now()
	w.SetNow(start)
	w.AddTile(apitest.Tile{Key: "budget"}, w.Person(apitest.Admin))
	w.Login(apitest.Admin)
	second, err := db.Open(w.Settings.DatabaseURL)
	if err != nil {
		t.Fatal(err)
	}
	defer second.Close()
	version := func() (v int) {
		t.Helper()
		// It changes when another connection has written
		if err := second.QueryRow("PRAGMA data_version").Scan(&v); err != nil {
			t.Fatal(err)
		}
		return v
	}
	before := version()
	w.Get("/api/session?app=budget").Want(200, "")
	noted := version()
	if noted == before {
		t.Fatal("the first use isn't noted: the test tells nothing")
	}
	w.SetNow(start.Add(time.Hour - time.Second))
	for _, path := range []string{"/api/session?app=budget", "/api/session", "/api/apps/budget/people", "/api/apps/budget/forward-auth"} {
		w.Get(path).Want(200, "")
		if got := version(); got != noted {
			t.Errorf("%s wrote", path)
		}
	}
	w.SetNow(start.Add(time.Hour))
	w.Get("/api/session?app=budget").Want(200, "")
	if version() == noted {
		t.Error("not noted after an hour")
	}
}

// The apps' client keeps a confirmed login for an hour while the hub fails, but ends it when told it is invalid or has
// no access: a database that can't be read or written must never say so.
func TestADatabaseFaultIsNoAnswerForAnApp(t *testing.T) {
	paths := []string{"/api/session?app=budget", "/api/apps/budget/people", "/api/apps/budget/forward-auth"}
	for fault, outsideToo := range map[string]bool{
		"ALTER TABLE people RENAME TO gone":       true,
		"ALTER TABLE ended_logins RENAME TO gone": false, // only hub logins are looked up there
		"ALTER TABLE tiles RENAME TO gone":        true,
		"ALTER TABLE tile_access RENAME TO gone":  true,
		"CREATE TRIGGER full BEFORE UPDATE ON tile_access BEGIN SELECT RAISE(ABORT, 'disk full'); END": true,
	} {
		w := apitest.New(t, apitest.Access)
		mama := w.AddPerson(apitest.Person{Name: "Mama", Parent: true, Email: "mama@example.ch"})
		w.AddTile(apitest.Tile{Key: "budget"}, mama)
		w.Login("Mama")
		callers := []apitest.Headers{nil, bearer(w.Cookie(auth.SessionCookie))}
		if outsideToo {
			callers = append(callers, apitest.Outside(w.CloudflareToken("mama@example.ch")))
		}
		w.Exec(fault)
		for _, path := range paths {
			for i, headers := range callers {
				if got := w.Get(path, headers); got.Status != 500 || got.Detail() != "unexpected error occurred" {
					t.Errorf("%s: %s, caller %d: %d %s", fault, path, i, got.Status, got.Body)
				}
			}
		}
		if logged := w.Logs(); !strings.Contains(logged, "level=ERROR") || strings.Contains(logged, "@example.ch") {
			t.Errorf("%s: logged %q", fault, logged)
		}
	}
}

func names(t *testing.T, got *apitest.Response) (names []string) {
	t.Helper()
	got.Want(200, "")
	var people []struct{ Name string }
	got.Decode(&people)
	for _, p := range people {
		names = append(names, p.Name)
	}
	return names
}

func TestPeopleOfAnApp(t *testing.T) {
	w := apitest.New(t, nil)
	admin := w.Person(apitest.Admin)
	lena := w.AddPerson(apitest.Person{Name: "Lena", Color: "#f59e0b"})
	max := w.AddPerson(apitest.Person{Name: "Max"})
	w.AddTile(apitest.Tile{Key: "budget"}, lena, admin)
	login := bearer(sessionToken(t, w, admin))
	wantRaw(t, w.Get("/api/apps/budget/people", login),
		`[{"id":1,"name":"Admin","role":"PARENT","color":null,"language":"de","theme":"aurora"},`+
			`{"id":2,"name":"Lena","role":"CHILD","color":"#f59e0b","language":"de","theme":"aurora"}]`)
	w.Get("/api/apps/budget/people", bearer(sessionToken(t, w, max))).Want(403, "no_access")
	w.Get("/api/apps/nope/people", login).Want(404, "app_not_found")
	w.Get("/api/apps/budget/people").Want(401, "not_logged_in")
	// Who isn't logged in doesn't learn which apps there are
	w.Get("/api/apps/nope/people").Want(401, "not_logged_in")
}

func TestInactivePeopleLeftOut(t *testing.T) {
	w := apitest.New(t, nil)
	admin := w.Person(apitest.Admin)
	w.AddTile(apitest.Tile{Key: "budget"}, admin, w.AddPerson(apitest.Person{Name: "Lena", Inactive: true}))
	if got := names(t, w.Get("/api/apps/budget/people", bearer(sessionToken(t, w, admin)))); !slices.Equal(got, []string{"Admin"}) {
		t.Errorf("%q", got)
	}
}

func TestPeopleFromOutside(t *testing.T) {
	w := apitest.New(t, apitest.Access)
	mama := w.AddPerson(apitest.Person{Name: "Mama", Parent: true, Email: "mama@example.ch"})
	w.AddTile(apitest.Tile{Key: "budget"}, mama)
	got := names(t, w.Get("/api/apps/budget/people", apitest.Outside(w.CloudflareToken("mama@example.ch"))))
	if !slices.Equal(got, []string{"Mama"}) {
		t.Errorf("%q", got)
	}
	// Through the tunnel a hub token counts for nothing
	w.Get("/api/apps/budget/people", both(apitest.Tunnel, bearer(sessionToken(t, w, mama)))).Want(401, "not_logged_in")
}

func TestRenamedKey(t *testing.T) {
	w := apitest.New(t, nil)
	admin := w.Person(apitest.Admin)
	w.AddTile(apitest.Tile{Key: "budget"}, admin)
	w.Exec("UPDATE tiles SET app_key = 'money'")
	login := bearer(sessionToken(t, w, admin))
	// The old key is gone; the people stay with the tile
	w.Get("/api/apps/budget/people", login).Want(404, "app_not_found")
	if got := names(t, w.Get("/api/apps/money/people", login)); !slices.Equal(got, []string{"Admin"}) {
		t.Errorf("%q", got)
	}
}

// Apps that need the addresses (the job tracking app: reminders, telling one's own mails apart) get them when a parent
// switches it on for that app's tile; only confirmed ones (2026-10-30)
func TestEmailAddressesOnlyForAppsAllowedTo(t *testing.T) {
	w := apitest.New(t, nil)
	admin := w.Person(apitest.Admin)
	w.AddTile(apitest.Tile{Key: "budget"}, admin, w.AddPerson(apitest.Person{Name: "Lena", Email: "lena@example.org"}),
		w.AddPerson(apitest.Person{Name: "Max"}))
	w.Exec("UPDATE people SET email_pending = 'max@example.org' WHERE name = 'Max'")
	login := bearer(sessionToken(t, w, admin))
	if got := w.Get("/api/apps/budget/people", login); got.Status != 200 || strings.Contains(string(got.Body), "email") {
		t.Errorf("%d %s", got.Status, got.Body)
	}
	w.Exec("UPDATE tiles SET share_email = 1")
	person := func(id int, name, role, email string) string {
		return fmt.Sprintf(`{"id":%d,"name":%q,"role":%q,"color":null,"language":"de","theme":"aurora","email":%s}`, id, name, role, email)
	}
	wantRaw(t, w.Get("/api/apps/budget/people", login), "["+person(1, "Admin", "PARENT", "null")+","+
		person(2, "Lena", "CHILD", `"lena@example.org"`)+","+person(3, "Max", "CHILD", "null")+"]")
}

// hub#12, see mealsAudience
func TestAnAppsOwnAudienceOnly(t *testing.T) {
	w := apitest.New(t, apitest.Access)
	mama := w.AddPerson(apitest.Person{Name: "Mama", Parent: true, Email: "mama@example.ch"})
	w.AddTile(apitest.Tile{Key: "budget", CFAudience: mealsAudience}, mama)
	own := apitest.Outside(w.CloudflareToken("mama@example.ch", jwt.MapClaims{"aud": []string{mealsAudience}}))
	other := apitest.Outside(w.CloudflareToken("mama@example.ch"))
	session := func(query string, headers apitest.Headers, field string, want bool) {
		t.Helper()
		if got := w.Get("/api/session"+query, headers).JSON(); got[field] != want {
			t.Errorf("%s: %v, want %s %v", query, got, field, want)
		}
	}
	session("?app=budget", own, "access", true)
	session("?app=budget", other, "valid", false)
	w.Get("/api/apps/budget/people", own).Want(200, "")
	w.Get("/api/apps/budget/people", other).Want(401, "not_logged_in")
	// Without the app, or for an app whose tile names no application, every family application counts as before
	session("", other, "valid", true)
	session("", own, "valid", false)
	w.Exec("UPDATE tiles SET cf_audience = NULL")
	session("?app=budget", other, "access", true)
	// The hub's own login is unaffected
	w.Exec("UPDATE tiles SET cf_audience = ?", sql.NullString{String: mealsAudience, Valid: true})
	session("?app=budget", bearer(sessionToken(t, w, mama)), "access", true)
}

// The apps' contract is in the README ("For apps"), so it can't drift from the code unnoticed. Python's test reads the
// OpenAPI document, which this backend doesn't publish.
func TestTheAppsContractIsDocumented(t *testing.T) {
	raw, err := os.ReadFile("../../../README.md")
	if err != nil {
		t.Fatal(err)
	}
	_, readme, _ := strings.Cut(string(raw), "## For apps")
	readme, _, _ = strings.Cut(readme, "\n## ")
	w := apitest.New(t, nil)
	w.AddTile(apitest.Tile{Key: "budget"}, w.Person(apitest.Admin))
	w.Login(apitest.Admin)
	session := w.Get("/api/session?app=budget").JSON()
	var people []map[string]any
	w.Get("/api/apps/budget/people").Decode(&people)

	// The person, in both places: {"id", "name", …}
	documented := regexp.MustCompile(`\{("\w+"(?:, "\w+")+)\}`).FindAllStringSubmatch(readme, -1)
	if len(documented) != 2 {
		t.Fatalf("the README has a person %d times", len(documented))
	}
	for _, found := range documented {
		for _, field := range regexp.MustCompile(`\w+`).FindAllString(found[1], -1) {
			for where, person := range map[string]any{"session": session["person"], "people": people[0]} {
				if _, there := person.(map[string]any)[field]; !there {
					t.Errorf("%s: no %s in %v", where, field, person)
				}
			}
		}
	}
	for _, text := range []string{
		"/api/session?app=<key>", "/api/apps/<key>/people", "/api/apps/<key>/forward-auth", "/.well-known/jwks.json",
		`{"valid": false, "person": null}`, `"access": true|false`, `"renew": true`, "`theme` in `/api/session`",
		"`X-Hub-User`", "`X-Hub-Name`", "`hub_renew_tried`",
	} {
		if !strings.Contains(readme, text) {
			t.Errorf("the README doesn't have %s", text)
		}
	}
	for _, field := range []string{"valid", "person", "access", "renew"} {
		if _, there := session[field]; !there {
			t.Errorf("no %s in %v", field, session)
		}
	}
}
