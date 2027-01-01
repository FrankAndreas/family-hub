package config_test

import (
	"bytes"
	"log/slog"
	"reflect"
	"strings"
	"testing"

	"github.com/frankandreas/family-hub/backend/internal/config"
)

// from reads the settings from these variables only.
func from(t *testing.T, env map[string]string) config.Settings {
	t.Helper()
	found, err := config.FromEnv(func(name string) string { return env[name] })
	if err != nil {
		t.Fatal(err)
	}
	return found
}

func TestSettingsFromTheEnvironment(t *testing.T) {
	found := from(t, map[string]string{
		"DEFAULT_LANGUAGE": " EN ",
		"COOKIE_INSECURE":  "1",
		"COOKIE_DOMAIN":    "",
		"CF_AUDIENCE":      "aud-1, ,aud-2",
		"HUB_PUBLIC_URL":   "https://home.local.example.ch/",
	})
	if found.DefaultLanguage != "en" {
		t.Errorf("DefaultLanguage = %q", found.DefaultLanguage)
	}
	if found.CookieSecure {
		t.Error("CookieSecure is on")
	}
	if found.CookieDomain != "" {
		t.Errorf("CookieDomain = %q", found.CookieDomain)
	}
	if want := []string{"aud-1", "aud-2"}; !reflect.DeepEqual(found.CFAudience, want) {
		t.Errorf("CFAudience = %q, want %q", found.CFAudience, want)
	}
	if found.HubPublicURL != "https://home.local.example.ch" {
		t.Errorf("HubPublicURL = %q", found.HubPublicURL)
	}
	if found.MailConfigured() {
		t.Error("mails are on")
	}
	// Unknown languages stay German
	if got := from(t, map[string]string{"DEFAULT_LANGUAGE": "fr"}).DefaultLanguage; got != "de" {
		t.Errorf("DEFAULT_LANGUAGE=fr: %q, want de", got)
	}
}

// Compose sets every variable, most of them empty: empty and blank mean the default, as unset does.
func TestEmptySettingsAreTheDefaults(t *testing.T) {
	want := config.Settings{
		DatabaseURL: "sqlite:///./data/hub.db", DataDir: "./data", DefaultLanguage: "de", CookieSecure: true,
	}
	for _, value := range []string{"", " \t"} {
		found, err := config.FromEnv(func(string) string { return value })
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(found, want) {
			t.Errorf("every variable %q: %+v, want %+v", value, found, want)
		}
	}
}

func TestEverySettingHasItsVariable(t *testing.T) {
	found := from(t, map[string]string{
		"DATABASE_URL":      " sqlite:////data/hub.db ",
		"DATA_DIR":          "/data",
		"INITIAL_ADMIN_PIN": "4711",
		"COOKIE_DOMAIN":     "local.example.ch",
		"COOKIE_INSECURE":   "true", // only "1" counts
		"CF_TEAM_DOMAIN":    "family.cloudflareaccess.example",
		"RESEND_API_KEY":    "key",
		"MAIL_FROM":         "hub@example.org",
		"HUB_PUBLIC_URL":    "https://home.local.example.ch",
		"MAIL_OUTBOX":       "/tmp/outbox",
		"PLANNER_URL":       "http://planner:8000//",
		"CHORES_URL":        "http://chores:8080/",
		"MEALS_URL":         "http://meals:8085/",
		"WALL_KEY":          " wall key ",
		"PHOTO_DIR":         "/photos",
		"WALL_HOSTS":        " Home.Local.example.ch,, wall.local.example.ch ",
		"ALLOWED_HOSTS":     " NAS.example.lan ,, 192.168.1.5",
	})
	want := config.Settings{
		DatabaseURL: "sqlite:////data/hub.db", DataDir: "/data", DefaultLanguage: "de", InitialAdminPIN: "4711",
		CookieDomain: "local.example.ch", CookieSecure: true, CFTeamDomain: "family.cloudflareaccess.example",
		ResendAPIKey: "key", MailFrom: "hub@example.org", HubPublicURL: "https://home.local.example.ch",
		MailOutbox: "/tmp/outbox", PlannerURL: "http://planner:8000", PhotoDir: "/photos",
		ChoresURL: "http://chores:8080", MealsURL: "http://meals:8085", WallKey: "wall key",
		WallHosts:    []string{"home.local.example.ch", "wall.local.example.ch"},
		AllowedHosts: []string{"nas.example.lan", "192.168.1.5"},
	}
	if !reflect.DeepEqual(found, want) {
		t.Errorf("found %+v\nwant  %+v", found, want)
	}
	if !found.MailConfigured() {
		t.Error("mails are off")
	}
}

// The links in mails reset PINs: never over plain http, except a development server on this machine
func TestAWrongAddressStopsTheStart(t *testing.T) {
	for _, address := range []string{
		"home.local.example.ch", "http://home.local.example.ch", "ftp://home.local.example.ch",
		"https://", "https:///path", "https://home local.example.ch", "https://home local.example.ch",
		"https://home.local.example.ch/a b", "http://localhost.example.ch", "http://localhost:", "HTTPS://home.local.example.ch",
	} {
		_, err := config.FromEnv(func(name string) string {
			return map[string]string{"HUB_PUBLIC_URL": address}[name]
		})
		if err == nil || !strings.Contains(err.Error(), "HUB_PUBLIC_URL") {
			t.Errorf("%q: %v, want an error naming HUB_PUBLIC_URL", address, err)
		}
	}
	for _, address := range []string{"http://localhost:3110", "http://127.0.0.1", "https://home.local.example.ch:8443/hub"} {
		if got := from(t, map[string]string{"HUB_PUBLIC_URL": address}).HubPublicURL; got != address {
			t.Errorf("%q became %q", address, got)
		}
	}
}

// A browser gets no cookie from net/http with a domain that can't stand in one: nobody could log in to the apps.
func TestACookieDomainNoCookieCanCarryStopsTheStart(t *testing.T) {
	for _, domain := range []string{
		"https://local.example.ch", "local.example.ch:443", "local.example.ch/", "local example.ch", "local.example.ch;",
		"*.example.ch", "local..example.ch", "köln.example.ch",
	} {
		_, err := config.FromEnv(func(name string) string {
			return map[string]string{"COOKIE_DOMAIN": domain}[name]
		})
		if err == nil || !strings.Contains(err.Error(), "COOKIE_DOMAIN") {
			t.Errorf("%q: %v, want an error naming COOKIE_DOMAIN", domain, err)
		}
	}
	for _, domain := range []string{"local.example.ch", ".local.example.ch", "localhost"} {
		if got := from(t, map[string]string{"COOKIE_DOMAIN": domain}).CookieDomain; got != domain {
			t.Errorf("%q became %q", domain, got)
		}
	}
}

// summary is what LogSummary logs about these variables.
func summary(t *testing.T, env map[string]string) string {
	t.Helper()
	var out bytes.Buffer
	before := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&out, nil)))
	defer slog.SetDefault(before)
	from(t, env).LogSummary()
	return out.String()
}

func TestHalfAMailSetupIsReported(t *testing.T) {
	logged := summary(t, map[string]string{"RESEND_API_KEY": "secret-key"})
	if !strings.Contains(logged, "mails are off") {
		t.Errorf("logged %q", logged)
	}
	if strings.Contains(logged, "secret-key") {
		t.Errorf("the key is in the log: %q", logged)
	}
}

func TestTheSummarySaysWhatIsOn(t *testing.T) {
	const (
		noAudience = "CF_TEAM_DOMAIN is set but CF_AUDIENCE isn't: nobody can log in from outside"
		openWall   = "The wall shows events or photos without a login: set WALL_HOSTS to the hub's name at home"
		noKey      = "CHORES_URL and MEALS_URL need WALL_KEY, the same as in those apps: no chores or menu on the wall"
		anyName    = "The login answers under any name: set COOKIE_DOMAIN or ALLOWED_HOSTS to the hub's names at home"
	)
	mails := map[string]string{
		"RESEND_API_KEY": "key", "MAIL_FROM": "hub@example.org", "HUB_PUBLIC_URL": "https://home.local.example.ch",
	}
	for _, c := range []struct {
		name     string
		env      map[string]string
		info     string
		warnings []string
	}{
		{"nothing", nil, "Login from outside: off. Mails: off.", []string{anyName}},
		{"named", map[string]string{"COOKIE_DOMAIN": "local.example.ch"}, "Login from outside: off. Mails: off.", nil},
		{"named otherwise", map[string]string{"ALLOWED_HOSTS": "nas"}, "Login from outside: off. Mails: off.", nil},
		{"mails", mails, "Login from outside: off. Mails: on.", nil},
		{"outside", map[string]string{"CF_TEAM_DOMAIN": "x", "CF_AUDIENCE": "y"}, "Login from outside: on. Mails: off.", []string{anyName}},
		{"half of outside", map[string]string{"CF_TEAM_DOMAIN": "x"}, "Login from outside: off. Mails: off.", []string{noAudience, anyName}},
		{"an open wall", map[string]string{"PHOTO_DIR": "/photos"}, "Login from outside: off. Mails: off.", []string{openWall, anyName}},
		{"no photo folder mounted", map[string]string{"PHOTO_DIR": "/dev/null"}, "Login from outside: off. Mails: off.", []string{anyName}},
		{"an open calendar", map[string]string{"PLANNER_URL": "http://planner"}, "Login from outside: off. Mails: off.", []string{openWall, anyName}},
		{"an open menu", map[string]string{"MEALS_URL": "http://meals", "WALL_KEY": "k"}, "Login from outside: off. Mails: off.", []string{openWall, anyName}},
		{"chores without a key", map[string]string{"CHORES_URL": "http://chores"}, "Login from outside: off. Mails: off.", []string{noKey, anyName}},
		{"a closed wall", map[string]string{"PHOTO_DIR": "/photos", "WALL_HOSTS": "home"}, "Login from outside: off. Mails: off.", nil},
	} {
		logged := summary(t, c.env)
		for _, want := range append(c.warnings, c.info) {
			if !strings.Contains(logged, want) {
				t.Errorf("%s: logged %q, want %q", c.name, logged, want)
			}
		}
		if n := strings.Count(logged, "level=WARN"); n != len(c.warnings) {
			t.Errorf("%s: %d warnings, want %d: %s", c.name, n, len(c.warnings), logged)
		}
	}
}

// The hub's names at home (hub hardening 2026-12-17, point 4)
func TestOwnHost(t *testing.T) {
	s := from(t, map[string]string{
		"COOKIE_DOMAIN": ".Local.Example.ch", "HUB_PUBLIC_URL": "https://Hub.example.net:8443/x", "WALL_HOSTS": "wall.lan",
		"ALLOWED_HOSTS": "nas.lan",
	})
	for host, want := range map[string]bool{
		"local.example.ch": true, "home.local.example.ch:443": true, "HOME.LOCAL.EXAMPLE.CH.": true,
		"hub.example.net": true, "hub.example.net:8443": true, "wall.lan": true, "nas.lan:80": true,
		"localhost": true, "127.0.0.1:8000": true, "[2001:db8::1]:443": true, "[::1]": true,
		"evil.example": false, "example.ch": false, "xlocal.example.ch": false, "local.example.ch.evil.example": false,
		"nas.lan.evil.example": false, "localhost.evil.example": false, "": false, ":80": false,
	} {
		if got := s.OwnHost(host); got != want {
			t.Errorf("%q: %v, want %v", host, got, want)
		}
	}
	if !from(t, nil).OwnHost("evil.example") {
		t.Error("without any name set, a name is refused")
	}
}
