// Package config reads the hub's settings from the environment (README_DOCKER.md lists them), once at the start.
package config

import (
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strings"

	"github.com/frankandreas/family-hub/backend/internal/pytext"
)

// Themes are the apps' looks (family-hub-theme); a person without a choice gets DefaultTheme.
var Themes = []string{"aurora", "light", "pastel"}

// DefaultTheme is the theme of people who haven't picked one.
const DefaultTheme = "aurora"

// Settings are the hub's settings. An empty string or list: not set.
type Settings struct {
	DatabaseURL string
	// DataDir has the signing key (and the database, by default).
	DataDir string
	// DefaultLanguage ("de" or "en") is the language of people who haven't picked one.
	DefaultLanguage string
	// InitialAdminPIN is the first parent's PIN on an empty database; random when unset.
	InitialAdminPIN string
	// CookieDomain is the login cookie's domain at home (e.g. local.<domain>); empty: the hub's own address only.
	CookieDomain string
	// CookieSecure is off only for plain http in development and tests (COOKIE_INSECURE=1).
	CookieSecure bool
	// CFTeamDomain and CFAudience are Cloudflare Access outside: the team's domain and the applications' audience tags.
	CFTeamDomain string
	CFAudience   []string
	// ResendAPIKey and MailFrom are for mails through Resend (PIN reset, address confirmation).
	ResendAPIKey string
	MailFrom     string
	// HubPublicURL is the hub's address at home, for the links in mails; without a trailing "/".
	HubPublicURL string
	// MailOutbox is for browser tests only: mails go to this file instead of Resend.
	MailOutbox string
	// PlannerURL is the planner as the backend reaches it, for the wall; empty: no calendar screen.
	PlannerURL string
	// ChoresURL and MealsURL are the chore app and the meal planner as the backend reaches them, for the wall; empty: none.
	// WallKey is the key they know the hub by, the same as in theirs.
	ChoresURL, MealsURL, WallKey string
	// PhotoDir is the wall's photo folder inside the container; empty: no photos (see photoDir).
	PhotoDir string
	// WallHosts are the names /api/wall/* answers under; empty: any.
	WallHosts []string
	// AllowedHosts are more names of the hub at home (ALLOWED_HOSTS), besides those of CookieDomain, HubPublicURL and
	// WallHosts: what answers at home without a login answers only under these (DNS rebinding).
	AllowedHosts []string
}

// publicURL is https, or plain http only for a development server on this machine. Go's \s is ASCII only: the class
// has Python's other whitespace too.
var publicURL = regexp.MustCompile(
	`^(https://[^/` + space + `]+|http://(localhost|127\.0\.0\.1)(:\d+)?)(/[^` + space + `]*)?$`)

const space = `\s\v\x1c-\x1f\x{85}\p{Z}`

// DatabaseURL is DATABASE_URL with its default. The commands for a backup need only this one, and work whatever is
// wrong with the other settings.
func DatabaseURL(getenv func(string) string) string {
	return value(getenv, "DATABASE_URL", "sqlite:///./data/hub.db")
}

// FromEnv reads the settings through getenv (os.Getenv). The error names the variable that stops the start.
func FromEnv(getenv func(string) string) (Settings, error) {
	env := func(name string) string { return value(getenv, name, "") }
	s := Settings{
		DatabaseURL:     DatabaseURL(getenv),
		DataDir:         value(getenv, "DATA_DIR", "./data"),
		DefaultLanguage: "de",
		InitialAdminPIN: env("INITIAL_ADMIN_PIN"),
		CookieDomain:    env("COOKIE_DOMAIN"),
		CookieSecure:    env("COOKIE_INSECURE") != "1",
		CFTeamDomain:    env("CF_TEAM_DOMAIN"),
		CFAudience:      list(env("CF_AUDIENCE")),
		ResendAPIKey:    env("RESEND_API_KEY"),
		MailFrom:        env("MAIL_FROM"),
		HubPublicURL:    env("HUB_PUBLIC_URL"),
		MailOutbox:      env("MAIL_OUTBOX"),
		PlannerURL:      strings.TrimRight(env("PLANNER_URL"), "/"),
		ChoresURL:       strings.TrimRight(env("CHORES_URL"), "/"),
		MealsURL:        strings.TrimRight(env("MEALS_URL"), "/"),
		WallKey:         env("WALL_KEY"),
		PhotoDir:        photoDir(env("PHOTO_DIR")),
		WallHosts:       list(strings.ToLower(env("WALL_HOSTS"))),
		AllowedHosts:    list(strings.ToLower(env("ALLOWED_HOSTS"))),
	}
	if strings.ToLower(env("DEFAULT_LANGUAGE")) == "en" {
		s.DefaultLanguage = "en"
	}
	if s.HubPublicURL != "" && !publicURL.MatchString(s.HubPublicURL) {
		return Settings{}, errors.New("HUB_PUBLIC_URL must start with https:// (e.g. https://home.local.<domain>)")
	}
	s.HubPublicURL = strings.TrimRight(s.HubPublicURL, "/")
	// net/http would leave such a domain out of the login cookie, and no app at home would get the login
	if err := (&http.Cookie{Name: "any", Domain: s.CookieDomain}).Valid(); err != nil {
		return Settings{}, errors.New("COOKIE_DOMAIN must be a domain alone (e.g. local.<domain>)")
	}
	return s, nil
}

// photoDir is PHOTO_DIR, or "" when something other than a folder is there: docker-compose.yml always says /photos, and
// mounts /dev/null there when .env names no PHOTO_FOLDER. A folder that is missing stays: that is a mistake to notice.
func photoDir(path string) string {
	if info, err := os.Stat(path); err == nil && !info.IsDir() {
		return ""
	}
	return path
}

// value is the variable without spaces around it; def when nothing is left.
func value(getenv func(string) string, name, def string) string {
	if v := pytext.Strip(getenv(name)); v != "" {
		return v
	}
	return def
}

// list is the entries of a comma-separated value, without the empty ones.
func list(s string) []string {
	var out []string
	for _, part := range strings.Split(s, ",") {
		if part = pytext.Strip(part); part != "" {
			out = append(out, part)
		}
	}
	return out
}

// MailConfigured tells whether the hub can send mails.
func (s Settings) MailConfigured() bool {
	return s.ResendAPIKey != "" && s.MailFrom != "" && s.HubPublicURL != ""
}

// LogSummary logs what is switched on, at the start; never a secret.
func (s Settings) LogSummary() {
	outside := s.CFTeamDomain != "" && len(s.CFAudience) > 0
	if s.CFTeamDomain != "" && !outside {
		slog.Warn("CF_TEAM_DOMAIN is set but CF_AUDIENCE isn't: nobody can log in from outside")
	}
	if (s.ResendAPIKey != "" || s.MailFrom != "" || s.HubPublicURL != "") && !s.MailConfigured() {
		slog.Warn("Mails need RESEND_API_KEY, MAIL_FROM and HUB_PUBLIC_URL; one is missing, so mails are off")
	}
	if (s.ChoresURL != "" || s.MealsURL != "") && s.WallKey == "" {
		slog.Warn("CHORES_URL and MEALS_URL need WALL_KEY, the same as in those apps: no chores or menu on the wall")
	}
	if (s.PlannerURL != "" || s.PhotoDir != "" || s.TodayOnWall()) && len(s.WallHosts) == 0 {
		slog.Warn("The wall shows events or photos without a login: set WALL_HOSTS to the hub's name at home")
	}
	if !s.KnowsItsNames() {
		slog.Warn("The login answers under any name: set COOKIE_DOMAIN or ALLOWED_HOSTS to the hub's names at home")
	}
	slog.Info(fmt.Sprintf("Login from outside: %s. Mails: %s.", onOff(outside), onOff(s.MailConfigured())))
}

// TodayOnWall tells whether the wall has today's chores or the menu.
func (s Settings) TodayOnWall() bool {
	return s.WallKey != "" && (s.ChoresURL != "" || s.MealsURL != "")
}

// KnowsItsNames tells whether any of the hub's names at home is set; without one, no name is refused.
func (s Settings) KnowsItsNames() bool {
	return s.CookieDomain != "" || s.HubPublicURL != "" || len(s.WallHosts) > 0 || len(s.AllowedHosts) > 0
}

// OwnHost tells whether a request's Host header (a name or an address, with or without a port) is one of the hub's at
// home: an IP address, localhost, a name of CookieDomain or under it, HubPublicURL's, or one of WallHosts and
// AllowedHosts. Any is, when none of these is set.
func (s Settings) OwnHost(host string) bool {
	if !s.KnowsItsNames() {
		return true
	}
	if name, _, err := net.SplitHostPort(host); err == nil {
		host = name
	}
	host = strings.TrimSuffix(strings.ToLower(strings.Trim(host, "[]")), ".")
	if host == "" {
		return false
	}
	if _, err := netip.ParseAddr(host); err == nil || host == "localhost" {
		return true
	}
	if domain := strings.ToLower(strings.TrimPrefix(s.CookieDomain, ".")); domain != "" &&
		(host == domain || strings.HasSuffix(host, "."+domain)) {
		return true
	}
	if u, err := url.Parse(s.HubPublicURL); err == nil && s.HubPublicURL != "" && host == strings.ToLower(u.Hostname()) {
		return true
	}
	return slices.Contains(s.WallHosts, host) || slices.Contains(s.AllowedHosts, host)
}

func onOff(on bool) string {
	if on {
		return "on"
	}
	return "off"
}
