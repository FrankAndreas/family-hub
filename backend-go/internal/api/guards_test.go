package api_test

import (
	"context"
	"net/http/httptest"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/frankandreas/family-hub/backend/internal/api"
	"github.com/frankandreas/family-hub/backend/internal/apitest"
	"github.com/frankandreas/family-hub/backend/internal/auth"
)

var parameter = regexp.MustCompile(`\{[^}]*\}`)

// Whoever may not use a route hears so whatever they send, in this order: the app header, the login, home, the manage
// cookie, the role. Only then the body is looked at.
func TestGuardsComeBeforeTheBody(t *testing.T) {
	w := apitest.New(t, apitest.Access)
	api.AddTestRoutes(w.Handler)
	w.AddPerson(apitest.Person{Name: "Mama", Parent: true, Email: "mama@example.ch"})
	w.AddPerson(apitest.Person{Name: "Lena"})
	mama := apitest.Outside(w.CloudflareToken("mama@example.ch"))
	nobody, child, parent, sessionOnly, mixed := w.Device(), w.Device(), w.Device(), w.Device(), w.Device()
	child.Login("Lena")
	parent.Login(apitest.Admin)
	sessionOnly.Login(apitest.Admin)
	sessionOnly.SetCookie(auth.ManageCookie, "")
	// The manage cookie of another login of the same person
	mixed.Login(apitest.Admin)
	mixed.SetCookie(auth.ManageCookie, parent.Cookie(auth.ManageCookie))

	seen := map[string]bool{}
	for _, route := range api.Routes(w.Handler) {
		if route.Method == "GET" {
			continue
		}
		t.Run(route.Method+" "+route.Path, func(t *testing.T) {
			path := parameter.ReplaceAllString(route.Path, "1")
			refused := func(who string, d *apitest.Device, status int, code string, headers ...apitest.Headers) {
				t.Helper()
				if got := d.Call(route.Method, path, `{"`, headers...); got.Status != status || got.Detail() != code {
					t.Errorf("%s: %d %s, want %d %s", who, got.Status, got.Body, status, code)
				}
			}
			// The last guard passed: the body's turn. A route without one would do its work
			allowed := func(who string, d *apitest.Device, headers ...apitest.Headers) {
				t.Helper()
				if !route.Body {
					return
				}
				if got := d.Call(route.Method, path, `{"`, headers...); got.Status != 422 {
					t.Errorf("%s: %d %s, want 422", who, got.Status, got.Body)
				}
			}
			seen[route.Access] = true
			for who, d := range map[string]*apitest.Device{"nobody": nobody, "a child": child, "a parent": parent} {
				refused(who+" without the app header", d, 403, "csrf", apitest.NoAppHeader)
				refused(who+" with another app's header", d, 403, "csrf", apitest.Headers{auth.AppHeader: "budget"})
			}
			refused("outside without the app header", nobody, 403, "csrf", mama, apitest.NoAppHeader)
			switch route.Access {
			case "open":
				allowed("nobody", nobody)
				return
			case "home", "wall":
				refused("outside", nobody, 403, "login_at_home_only", mama)
				allowed("nobody", nobody)
				return
			}
			refused("nobody", nobody, 401, "not_logged_in")
			refused("nobody outside", nobody, 401, "not_logged_in", apitest.Tunnel)
			refused("a home login outside", parent, 401, "not_logged_in", apitest.Tunnel)
			switch route.Access {
			case "person":
				allowed("a child", child)
				allowed("a parent without the manage cookie", sessionOnly)
				allowed("outside", nobody, mama)
				return
			case "manager", "parent", "manager-or-outside":
			default:
				t.Fatalf("access %q: what may they do?", route.Access)
			}
			if route.Access == "manager-or-outside" {
				allowed("outside", nobody, mama)
			} else {
				refused("outside", nobody, 403, "manage_at_home_only", mama)
			}
			refused("without the manage cookie", sessionOnly, 403, "login_again")
			refused("with another login's manage cookie", mixed, 403, "login_again")
			if route.Access == "parent" {
				refused("a child", child, 403, "parents_only")
			} else {
				allowed("a child", child)
			}
			allowed("a parent", parent)
		})
	}
	if len(seen) != 6 {
		t.Errorf("only routes for %v", seen)
	}
}

// The manage token names the login (sid) and the person: only both together manage.
func TestAnotherPersonsManageTokenManagesNothing(t *testing.T) {
	w := apitest.New(t, nil)
	api.AddTestRoutes(w.Handler)
	lena := w.AddPerson(apitest.Person{Name: "Lena"})
	w.Login(apitest.Admin)
	claims, _ := auth.NewTokens(w.Key, w.Now).Claims(w.Cookie(auth.SessionCookie), auth.TypeSession)
	for _, c := range []struct {
		person, version int64
		status          int
	}{{1, 0, 200}, {lena.ID, 0, 403}, {1, 1, 403}} {
		_, manage, err := auth.NewTokens(w.Key, w.Now).Issue(c.person, c.version, claims.JTI)
		if err != nil {
			t.Fatal(err)
		}
		w.SetCookie(auth.ManageCookie, manage)
		if got := w.Call("POST", "/api/_test/manager", map[string]string{"name": "x"}); got.Status != c.status {
			t.Errorf("person %d, version %d: %d %s, want %d", c.person, c.version, got.Status, got.Body, c.status)
		}
	}
}

// The apps' client keeps a confirmed login for an hour while the hub fails, but ends it when told it is invalid: a
// database that can't be read must never say so.
func TestAnUnreadableDatabaseIsNoMissingLogin(t *testing.T) {
	for _, table := range []string{"people", "ended_logins"} {
		w := apitest.New(t, apitest.Access)
		api.AddTestRoutes(w.Handler)
		w.AddPerson(apitest.Person{Name: "Mama", Parent: true, Email: "mama@example.ch"})
		w.Login(apitest.Admin)
		outside := apitest.Outside(w.CloudflareToken("mama@example.ch"))
		w.Exec("ALTER TABLE " + table + " RENAME TO gone")
		failed := func(what string, got *apitest.Response) {
			t.Helper()
			if got.Status != 500 || got.Detail() != "unexpected error occurred" || got.Header["Set-Cookie"] != nil {
				t.Errorf("without %s, %s: %d %s, want 500", table, what, got.Status, got.Body)
			}
		}
		failed("me at home", w.Get("/api/me"))
		for _, who := range []string{"person", "manager", "parent"} {
			failed(who, w.Call("POST", "/api/_test/"+who, map[string]string{"name": "x"}))
		}
		if table == "people" {
			failed("me outside", w.Get("/api/me", outside))
			failed("a manager's route outside", w.Call("POST", "/api/_test/manager", `{"`, outside))
		}
		if logged := w.Logs(); !strings.Contains(logged, "no such table") || strings.Contains(logged, "@example.ch") {
			t.Errorf("logged %q, want the fault without the address", logged)
		}
		// What is refused without the database stays so
		w.Device().Get("/api/me").Want(401, "not_logged_in")
		w.Get("/api/me", apitest.Outside("nonsense")).Want(401, "not_logged_in")
	}
}

// Somebody who left the page while it loaded is no fault of the database.
func TestARequestThatWentAwayIsNoFault(t *testing.T) {
	w := apitest.New(t, nil)
	w.Login(apitest.Admin)
	ctx, leave := context.WithCancel(t.Context())
	leave()
	r := httptest.NewRequestWithContext(ctx, "GET", "/api/me", nil)
	r.Header.Set("Cookie", auth.SessionCookie+"="+w.Cookie(auth.SessionCookie))
	rec := httptest.NewRecorder()
	w.Handler.ServeHTTP(rec, r)
	if rec.Code != 500 || w.Logs() != "" {
		t.Errorf("%d, logged %q; want 500 and nothing", rec.Code, w.Logs())
	}
}

func TestTheGuardsTellWhoIsAsking(t *testing.T) {
	w := apitest.New(t, nil)
	api.AddTestRoutes(w.Handler)
	w.Login(apitest.Admin)
	for _, who := range []string{"person", "manager", "parent"} {
		got := w.Call("POST", "/api/_test/"+who, map[string]string{"name": "x"})
		if got.Status != 200 || string(got.Body) != "\"Admin\"\n" {
			t.Errorf("%s: %d %s", who, got.Status, got.Body)
		}
	}
}

// openRoutes answer anybody, also from outside and without a login. Think before adding one.
var openRoutes = []string{
	"GET /.well-known/jwks.json",
	"GET /api/config",
	"GET /api/keys",
	"POST /api/logout",
	"GET /api/session",
	"GET /health",
}

func TestEveryRouteSaysWhoMayUseIt(t *testing.T) {
	w := apitest.New(t, nil)
	// Where a path has an app's key
	w.AddTile(apitest.Tile{Key: "1"})
	var openNow []string
	for _, route := range api.Routes(w.Handler) {
		name := route.Method + " " + route.Path
		var headers apitest.Headers
		status, code := 401, "not_logged_in"
		switch route.Access {
		case "open":
			openNow = append(openNow, name)
			continue
		case "home", "wall":
			headers, status, code = apitest.Tunnel, 403, "login_at_home_only"
		case "gate":
			path := parameter.ReplaceAllString(route.Path, "1")
			for _, headers := range []apitest.Headers{nil, apitest.Tunnel} {
				if got := w.Get(path, headers); got.Status != 401 || string(got.Body) != "Nicht angemeldet." {
					t.Errorf("%s: %d %s, want 401 in plain text", name, got.Status, got.Body)
				}
			}
			continue
		case "person", "manager", "parent", "manager-or-outside", "app":
		default:
			t.Errorf("%s doesn't say who may use it (%q)", name, route.Access)
		}
		// What it says is also what it does
		path := parameter.ReplaceAllString(route.Path, "1")
		if got := w.Call(route.Method, path, nil, headers); got.Status != status || got.Detail() != code {
			t.Errorf("%s: %d %s, want %d %s", name, got.Status, got.Body, status, code)
		}
	}
	if !slices.Equal(openNow, openRoutes) {
		t.Errorf("open to anybody: %q, want %q", openNow, openRoutes)
	}
}
