package api_test

import (
	"slices"
	"strings"
	"testing"

	"github.com/frankandreas/family-hub/backend/internal/api"
	"github.com/frankandreas/family-hub/backend/internal/apitest"
)

// Hub hardening 2026-12-17, point 4: a web page opened at home can point a name of its own at the hub (DNS rebinding)
// and so reach what answers at home without a login. Those routes answer only under the hub's own names. Invented
// names only.

// hostEnv names the hub as on the NAS: the cookie's domain, the address in mails and one more name.
var hostEnv = map[string]string{
	"COOKIE_DOMAIN": "local.example.ch", "ALLOWED_HOSTS": " NAS.Example.lan ,, diskstation ",
	"RESEND_API_KEY": "test", "MAIL_FROM": "hub@example.org", "HUB_PUBLIC_URL": "https://hub.example.net",
}

// call sends the request with this Host header.
func call(d *apitest.Device, method, path, host string, body any) *apitest.Response {
	r := d.Request(method, path, body)
	r.Host = host
	return d.Do(r)
}

// noLoginAtHome are the routes a browser at home reaches without a login, with a body each would take.
var noLoginAtHome = map[string]any{
	"GET /api/config":              nil,
	"GET /api/people/public":       nil,
	"POST /api/login":              map[string]string{"name": "Admin", "pin": apitest.AdminPIN},
	"POST /api/pin-reset":          map[string]string{"name": "Admin"},
	"POST /api/pin-reset/confirm":  map[string]string{"token": "x", "pin": "2468"},
	"POST /api/email-confirm":      map[string]string{"token": "x"},
	"GET /api/wall/config":         nil,
	"GET /api/wall/events":         nil,
	"GET /api/wall/today":          nil,
	"GET /api/wall/weather":        nil,
	"GET /api/wall/photos":         nil,
	"GET /api/wall/photos/{photo}": nil,
}

func refusedForTheName(got *apitest.Response) bool {
	return got.Status == 400 && string(got.Body) == "{\"detail\":\"bad_host\"}\n"
}

func TestNoLoginRoutesRefuseAForeignHost(t *testing.T) {
	w := apitest.New(t, hostEnv)
	for route, body := range noLoginAtHome {
		method, path, _ := strings.Cut(route, " ")
		path = parameter.ReplaceAllString(path, "0123456789abcdef")
		for _, host := range []string{"evil.example", "evil.example:8086", "local.example.ch.evil.example", "xlocal.example.ch", ""} {
			if got := call(w.Device(), method, path, host, body); !refusedForTheName(got) {
				t.Errorf("%s %s: %d %s", host, route, got.Status, got.Body)
			}
		}
	}
	// Refused before anything is done: no wrong PIN counted, no login
	if tries := w.Person(apitest.Admin).FailedLogins; tries != 0 {
		t.Errorf("%d wrong PINs", tries)
	}
	if !strings.Contains(w.Logs(), `host=evil.example:8086`) {
		t.Errorf("the refusal isn't logged with the name: %s", w.Logs())
	}
}

func TestNoLoginRoutesAnswerTheHubsOwnNames(t *testing.T) {
	w := apitest.New(t, hostEnv)
	for _, host := range []string{
		"home.local.example.ch", "HOME.local.example.ch:443", "local.example.ch", "a.b.local.example.ch.",
		"hub.example.net", "nas.example.lan", "diskstation:8086",
		"localhost", "localhost:3110", "192.168.1.5", "192.168.1.5:8086", "[::1]:8000", "[fe80::1]", "::1",
	} {
		for route, body := range noLoginAtHome {
			method, path, _ := strings.Cut(route, " ")
			path = parameter.ReplaceAllString(path, "0123456789abcdef")
			if got := call(w.Device(), method, path, host, body); refusedForTheName(got) {
				t.Errorf("%s %s: refused", host, route)
			}
		}
		call(w.Device(), "POST", "/api/login", host, noLoginAtHome["POST /api/login"]).Want(200, "")
	}
}

// What the apps and the gates ask server to server, under a container's name, never looks at the name; nor does what
// takes a login
func TestOtherRoutesDontLookAtTheHost(t *testing.T) {
	w := apitest.New(t, hostEnv)
	w.AddTile(apitest.Tile{Key: "1"})
	checked := []string{}
	for _, route := range api.Routes(w.Handler) {
		name := route.Method + " " + route.Path
		if _, ok := noLoginAtHome[name]; ok {
			checked = append(checked, name)
			continue
		}
		path := parameter.ReplaceAllString(route.Path, "1")
		if got := call(w.Device(), route.Method, path, "hub-backend:8000", nil); refusedForTheName(got) {
			t.Errorf("%s: refused", name)
		}
	}
	slices.Sort(checked)
	want := make([]string, 0, len(noLoginAtHome))
	for route := range noLoginAtHome {
		want = append(want, route)
	}
	slices.Sort(want)
	if !slices.Equal(checked, want) {
		t.Errorf("routes %q, want %q", checked, want)
	}
	// A login and its session check, under the container's name
	w.Login(apitest.Admin)
	if got := call(w.Browser(), "GET", "/api/session", "hub-backend:8000", nil); got.Status != 200 {
		t.Errorf("session: %d %s", got.Status, got.Body)
	}
}

// From outside the tunnel names the hub; the routes refuse or answer as before
func TestOutsideIsNotAskedForTheName(t *testing.T) {
	w := apitest.New(t, hostEnv)
	r := w.Browser().Request("GET", "/api/config", nil, apitest.Tunnel)
	r.Host = "hub.example.ch"
	w.Browser().Do(r).Want(200, "")
	r = w.Browser().Request("POST", "/api/login", map[string]string{"name": "Admin", "pin": apitest.AdminPIN}, apitest.Tunnel)
	r.Host = "hub.example.ch"
	w.Browser().Do(r).Want(403, "login_at_home_only")
}

// Without any of the hub's names set there is nothing to check against: any name, as before (the start warns)
func TestNoNamesNoCheck(t *testing.T) {
	w := apitest.New(t, map[string]string{"ALLOWED_HOSTS": ""})
	call(w.Device(), "POST", "/api/login", "evil.example", noLoginAtHome["POST /api/login"]).Want(200, "")
	w = apitest.New(t, map[string]string{"ALLOWED_HOSTS": "nas.example.lan"})
	call(w.Device(), "POST", "/api/login", "evil.example", noLoginAtHome["POST /api/login"]).Want(400, "bad_host")
}
