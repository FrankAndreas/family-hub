package api_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/frankandreas/family-hub/backend/internal/apitest"
)

// The wall's settings, which parents change at home, and the wall's own endpoints: no login, home only, and only under
// the names in WALL_HOSTS (DNS rebinding). Invented names and places.

// wallPaths are everything the wall reads; they answer 200 or 404 here, the guards come first.
var wallPaths = []string{
	"/api/wall/config",
	"/api/wall/events",
	"/api/wall/today",
	"/api/wall/weather",
	"/api/wall/photos",
	"/api/wall/photos/0123456789abcdef",
}

const wallHosts = "home.local.example.ch"

// calledAs sends a GET with this Host header.
func calledAs(d *apitest.Device, path, host string) *apitest.Response {
	r := d.Request("GET", path, nil)
	r.Host = host
	return d.Do(r)
}

func wallSettings(t *testing.T, d *apitest.Device) map[string]any {
	t.Helper()
	got := d.Get("/api/wall/settings")
	got.Want(200, "")
	return got.JSON()
}

func putWall(d *apitest.Device, settings map[string]any, changes map[string]any) *apitest.Response {
	body := map[string]any{}
	for k, v := range settings {
		body[k] = v
	}
	for k, v := range changes {
		body[k] = v
	}
	return d.Call("PUT", "/api/wall/settings", body)
}

func TestDefaultsWithoutARow(t *testing.T) {
	w := apitest.New(t, nil)
	c := w.Get("/api/wall/config")
	c.Want(200, "")
	got := c.JSON()
	for key, want := range map[string]any{
		"calendar_seconds": 30.0, "today_seconds": 20.0, "clock_seconds": 15.0, "photo_seconds": 8.0, "photos_per_round": 4.0,
		"hold_minutes": 3.0, "night_from": "22:00", "night_to": "06:30", "night_style": "dim", "theme": "aurora",
		"language": "de", "screens": map[string]any{"calendar": false, "today": false, "weather": false, "photos": false},
	} {
		if fmt.Sprint(got[key]) != fmt.Sprint(want) {
			t.Errorf("%s: %v, want %v", key, got[key], want)
		}
	}
	for _, key := range []string{"latitude", "longitude"} {
		if _, there := got[key]; there {
			t.Errorf("the wall's config has %s", key)
		}
	}
	// Reading, by the wall or by a parent, never stores them
	w.Login(apitest.Admin)
	settings := wallSettings(t, w.Browser())
	if settings["latitude"] != nil || settings["longitude"] != nil || settings["theme"] != "aurora" {
		t.Errorf("the parents' settings: %v", settings)
	}
	var rows int
	if err := w.DB.QueryRow("SELECT count(*) FROM wall_settings").Scan(&rows); err != nil || rows != 0 {
		t.Errorf("%d rows after reading (%v), want 0", rows, err)
	}
}

func TestScreensFollowConfiguration(t *testing.T) {
	for _, c := range []struct {
		env  map[string]string
		want map[string]any
	}{
		{map[string]string{"PLANNER_URL": "http://192.168.1.5:8090", "PHOTO_DIR": t.TempDir()},
			map[string]any{"calendar": true, "today": false, "weather": false, "photos": true}},
		{map[string]string{"CHORES_URL": "http://192.168.1.5:8080", "WALL_KEY": "k"},
			map[string]any{"calendar": false, "today": true, "weather": false, "photos": false}},
		{map[string]string{"MEALS_URL": "http://192.168.1.5:8085", "WALL_KEY": "k"},
			map[string]any{"calendar": false, "today": true, "weather": false, "photos": false}},
		// Without the key the apps refuse
		{map[string]string{"MEALS_URL": "http://192.168.1.5:8085"},
			map[string]any{"calendar": false, "today": false, "weather": false, "photos": false}},
	} {
		got := apitest.New(t, c.env).Get("/api/wall/config").JSON()["screens"]
		if fmt.Sprint(got) != fmt.Sprint(c.want) {
			t.Errorf("%v: screens %v, want %v", c.env, got, c.want)
		}
	}
}

// Settings saved before the screen of today's chores and menu: its seconds are the default's until a parent saves
func TestTodaySecondsBesideOlderSettings(t *testing.T) {
	w := apitest.New(t, nil)
	w.Login(apitest.Admin)
	putWall(w.Browser(), wallSettings(t, w.Browser()), map[string]any{"clock_seconds": 44}).Want(200, "")
	if _, err := w.DB.Exec("DELETE FROM wall_today"); err != nil {
		t.Fatal(err)
	}
	if got := wallSettings(t, w.Browser()); got["today_seconds"] != 20.0 || got["clock_seconds"] != 44.0 {
		t.Errorf("%v, want 20 and the saved 44", got)
	}
	for _, seconds := range []float64{45, 50} {
		putWall(w.Browser(), wallSettings(t, w.Browser()), map[string]any{"today_seconds": seconds}).Want(200, "")
		if got := w.Get("/api/wall/config").JSON(); got["today_seconds"] != seconds {
			t.Errorf("the wall's today_seconds is %v, want %v", got["today_seconds"], seconds)
		}
	}
}

func TestWallConfigRefusedThroughTheTunnel(t *testing.T) {
	w := apitest.New(t, nil)
	w.Get("/api/wall/config", apitest.Tunnel).Want(403, "login_at_home_only")
}

func TestParentSavesRoundedCoordinates(t *testing.T) {
	w := apitest.New(t, nil)
	w.Login(apitest.Admin)
	saved := putWall(w.Browser(), wallSettings(t, w.Browser()), map[string]any{"latitude": 47.376887, "longitude": 8.541694})
	saved.Want(200, "")
	if got := saved.JSON(); got["latitude"] != 47.38 || got["longitude"] != 8.54 {
		t.Errorf("saved %v, %v; want 47.38, 8.54", got["latitude"], got["longitude"])
	}
	if got := wallSettings(t, w.Browser()); got["latitude"] != 47.38 {
		t.Errorf("read back %v, want 47.38", got["latitude"])
	}
	screens := w.Get("/api/wall/config").JSON()["screens"].(map[string]any)
	if screens["weather"] != true {
		t.Errorf("screens %v: weather is on once there are coordinates", screens)
	}
}

// Python's round, by the exact value of the number and ties to even: 47.375 is a tie, 8.545 is below one, and a negative
// number that rounds to zero keeps its sign.
func TestRoundingAsPython(t *testing.T) {
	w := apitest.New(t, nil)
	w.Login(apitest.Admin)
	base := wallSettings(t, w.Browser())
	for _, c := range []struct{ in, want float64 }{
		{47.375, 47.38}, {8.545, 8.54}, {-0.005, -0.01}, {0.005, 0.01}, {2.675, 2.67}, {1.005, 1.0}, {0.125, 0.12},
		{0.135, 0.14}, {89.995, 90}, {-0.001, 0},
	} {
		got := putWall(w.Browser(), base, map[string]any{"latitude": c.in, "longitude": c.in}).JSON()
		if got["latitude"] != c.want || got["longitude"] != c.want {
			t.Errorf("%v saved as %v, %v; want %v", c.in, got["latitude"], got["longitude"], c.want)
		}
	}
	if err := w.DB.QueryRow("SELECT 1 FROM wall_settings WHERE id = 1 AND latitude = 0").Scan(new(int)); err != nil {
		t.Errorf("-0.001 is stored as zero: %v", err)
	}
}

func TestWallSettingsNeedALogin(t *testing.T) {
	w := apitest.New(t, nil)
	w.Get("/api/wall/settings").Want(401, "not_logged_in")
}

func TestAChildCannotChangeTheWall(t *testing.T) {
	w := apitest.New(t, nil)
	w.AddPerson(apitest.Person{Name: "Lea"})
	w.Login("Lea")
	w.Get("/api/wall/settings").Want(403, "parents_only")
}

func TestWallSettingsNotFromOutside(t *testing.T) {
	w := apitest.New(t, nil)
	w.Login(apitest.Admin)
	body := wallSettings(t, w.Browser())
	if got := w.Call("PUT", "/api/wall/settings", body, apitest.Tunnel); got.Status != 401 {
		t.Errorf("%d %s, want 401", got.Status, got.Body)
	}
}

func TestWallBounds(t *testing.T) {
	w := apitest.New(t, nil)
	w.Login(apitest.Admin)
	base := wallSettings(t, w.Browser())
	for _, change := range []map[string]any{
		{"calendar_seconds": 4}, {"today_seconds": 4}, {"today_seconds": 601}, {"clock_seconds": 601}, {"photo_seconds": 4}, {"photos_per_round": 21},
		{"photos_per_round": 0}, {"hold_minutes": 0}, {"hold_minutes": 61}, {"night_from": "25:00"},
		{"night_to": "12:60"}, {"night_to": "6:30"}, {"night_to": "06:30\n"}, {"night_style": "off"}, {"theme": "neon"},
		{"latitude": 47.4, "longitude": nil}, {"latitude": nil, "longitude": 8.5}, {"latitude": 91, "longitude": 8},
		{"latitude": 47, "longitude": -180.5}, {"night_from": nil}, {"night_to": nil}, {"latitude": "47"},
	} {
		if got := putWall(w.Browser(), base, change); got.Status != 422 {
			t.Errorf("%v: %d %s, want 422", change, got.Status, got.Body)
		}
	}
	// Every key is required, also the ones that may be null
	for key := range base {
		body := map[string]any{}
		for k, v := range base {
			if k != key {
				body[k] = v
			}
		}
		if got := w.Call("PUT", "/api/wall/settings", body); got.Status != 422 {
			t.Errorf("without %s: %d %s, want 422", key, got.Status, got.Body)
		}
	}
	// What is on the edge is fine, and so are unknown keys
	edge := map[string]any{"calendar_seconds": 5, "clock_seconds": 600, "photos_per_round": 20, "hold_minutes": 60,
		"night_from": "00:00", "night_to": "23:59", "latitude": -90, "longitude": 180, "unknown": 1}
	putWall(w.Browser(), base, edge).Want(200, "")
	// Python's \d takes any decimal digit
	putWall(w.Browser(), base, map[string]any{"night_from": "0\u0662:3\u0660"}).Want(200, "")
}

func TestNightOff(t *testing.T) {
	w := apitest.New(t, nil)
	w.Login(apitest.Admin)
	saved := putWall(w.Browser(), wallSettings(t, w.Browser()), map[string]any{"night_from": nil, "night_to": nil}).JSON()
	if saved["night_from"] != nil || saved["night_to"] != nil {
		t.Errorf("saved %v, %v; want none", saved["night_from"], saved["night_to"])
	}
	if got := w.Get("/api/wall/config").JSON(); got["night_from"] != nil {
		t.Errorf("the wall's night_from is %v, want null", got["night_from"])
	}
}

func TestWallThemeSaved(t *testing.T) {
	w := apitest.New(t, nil)
	w.Login(apitest.Admin)
	putWall(w.Browser(), wallSettings(t, w.Browser()), map[string]any{"theme": "light", "night_style": "black"}).Want(200, "")
	got := w.Get("/api/wall/config").JSON()
	if got["theme"] != "light" || got["night_style"] != "black" {
		t.Errorf("theme %v, night style %v; want light, black", got["theme"], got["night_style"])
	}
}

// A parent who was deactivated while the request was on its way saves nothing.
func TestWallSavedOnlyByWhoIsStillAParent(t *testing.T) {
	w := apitest.New(t, nil)
	w.Login(apitest.Admin)
	base := wallSettings(t, w.Browser())
	w.Exec("UPDATE people SET role = 'CHILD' WHERE name = ?", apitest.Admin)
	putWall(w.Browser(), base, map[string]any{"theme": "light"}).Want(403, "parents_only")
	var rows int
	if err := w.DB.QueryRow("SELECT count(*) FROM wall_settings").Scan(&rows); err != nil || rows != 0 {
		t.Errorf("%d rows (%v), want 0", rows, err)
	}
}

func TestWallOpenWithoutALogin(t *testing.T) {
	apitest.New(t, nil).Get("/api/wall/config").Want(200, "")
}

func TestWallHostsRefuseOtherNames(t *testing.T) {
	w := apitest.New(t, map[string]string{"WALL_HOSTS": wallHosts})
	calledAs(w.Browser(), "/api/wall/config", "evil.example").Want(400, "bad_host")
	for _, host := range []string{"HOME.local.example.ch:443", wallHosts, "home.local.example.ch:8080"} {
		if got := calledAs(w.Browser(), "/api/wall/config", host); got.Status != 200 {
			t.Errorf("%s: %d %s, want 200", host, got.Status, got.Body)
		}
	}
}

// The name is what Python takes: all before the last ":", without brackets. That leaves part of an IPv6 address without
// a port, which no WALL_HOSTS entry is.
func TestHostNameAsPython(t *testing.T) {
	w := apitest.New(t, map[string]string{"WALL_HOSTS": "::1, 10.0.0.2"})
	for host, status := range map[string]int{
		"[::1]:8080": 200, "[::1]": 400, "::1": 400, "10.0.0.2": 200, "10.0.0.2:80": 200, "10.0.0.3:80": 400, "": 400,
	} {
		if got := calledAs(w.Browser(), "/api/wall/config", host); got.Status != status {
			t.Errorf("Host %q: %d, want %d", host, got.Status, status)
		}
	}
}

func TestWallHostsLeaveTheSessionAlone(t *testing.T) {
	w := apitest.New(t, map[string]string{"WALL_HOSTS": wallHosts})
	if got := calledAs(w.Browser(), "/api/session", "192.168.1.5"); got.Status != 200 {
		t.Errorf("%d %s, want 200", got.Status, got.Body)
	}
}

func TestWallHostsAreNotAskedOfTheSettings(t *testing.T) {
	w := apitest.New(t, map[string]string{"WALL_HOSTS": wallHosts})
	w.Login(apitest.Admin)
	if got := calledAs(w.Browser(), "/api/wall/settings", "192.168.1.5"); got.Status != 200 {
		t.Errorf("%d %s, want 200", got.Status, got.Body)
	}
}

func TestEveryWallEndpointRefusedThroughTheTunnel(t *testing.T) {
	w := apitest.New(t, nil)
	for _, path := range wallPaths {
		w.Get(path, apitest.Tunnel).Want(403, "login_at_home_only")
	}
}

func TestEveryWallEndpointRefusesOtherNames(t *testing.T) {
	w := apitest.New(t, map[string]string{"WALL_HOSTS": wallHosts})
	for _, path := range wallPaths {
		calledAs(w.Browser(), path, "evil.example").Want(400, "bad_host")
		// At home first: the tunnel's answer doesn't depend on the name
		r := w.Request("GET", path, nil, apitest.Tunnel)
		r.Host = "evil.example"
		w.Do(r).Want(403, "login_at_home_only")
	}
}

func TestWallEndpointsWithNothingBehindThem(t *testing.T) {
	w := apitest.New(t, nil)
	for path, code := range map[string]string{
		"/api/wall/weather": "no_weather", "/api/wall/events": "no_events", "/api/wall/today": "no_today", "/api/wall/photos": "no_photos",
		"/api/wall/photos/0123456789abcdef": "photo_not_found",
	} {
		w.Get(path).Want(404, code)
	}
}

// As in Python: a database that can't be read is a 500, not an empty wall. What needs no database goes on.
func TestADatabaseFaultIsNoEmptyWall(t *testing.T) {
	w := apitest.New(t, map[string]string{"PHOTO_DIR": t.TempDir()})
	w.Login(apitest.Admin)
	base := wallSettings(t, w.Browser())
	w.Exec("ALTER TABLE wall_settings RENAME TO gone")
	for _, path := range []string{"/api/wall/config", "/api/wall/weather", "/api/wall/settings"} {
		w.Get(path).Want(500, "unexpected error occurred")
	}
	putWall(w.Browser(), base, nil).Want(500, "unexpected error occurred")
	w.Get("/api/wall/photos").Want(200, "")
	w.Get("/api/wall/events").Want(404, "no_events")
	if logged := w.Logs(); !strings.Contains(logged, "no such table") {
		t.Errorf("logged %q, want the fault", logged)
	}
}

func TestADatabaseFaultWhileSavingTheWall(t *testing.T) {
	w := apitest.New(t, nil)
	w.Login(apitest.Admin)
	base := wallSettings(t, w.Browser())
	w.Exec("CREATE TRIGGER full BEFORE INSERT ON wall_settings BEGIN SELECT RAISE(ABORT, 'disk full'); END")
	putWall(w.Browser(), base, map[string]any{"theme": "light"}).Want(500, "unexpected error occurred")
	if got := wallSettings(t, w.Browser()); got["theme"] != "aurora" {
		t.Errorf("theme %v after a failed save, want aurora", got["theme"])
	}
	if logged := w.Logs(); !strings.Contains(logged, "saving the wall's settings") {
		t.Errorf("logged %q, want the fault", logged)
	}
}
