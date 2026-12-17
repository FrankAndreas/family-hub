package auth_test

import (
	"net/http"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/frankandreas/family-hub/backend/internal/auth"
)

func asking(cookies ...string) *http.Request {
	return &http.Request{Header: http.Header{"Cookie": cookies}}
}

// A browser sends the cookie of a narrower path or domain first, whoever set it.
func TestTheLastOfTwoCookiesCounts(t *testing.T) {
	for _, r := range []*http.Request{
		asking("hub_session=a; hub_session=b"),
		asking("hub_session=a", "hub_session=b"),
	} {
		if got := auth.Cookie(r, auth.SessionCookie); got != "b" {
			t.Errorf("%q: %q, want b", r.Header["Cookie"], got)
		}
	}
	if got := auth.Cookie(&http.Request{}, auth.SessionCookie); got != "" {
		t.Errorf("without cookies: %q", got)
	}
}

func TestCookiesAreReadAsPython(t *testing.T) {
	cases := fromPython(t).CookiesRead
	if len(cases) == 0 {
		t.Fatal("no cases")
	}
	for _, c := range cases {
		if got := auth.Cookie(asking(c.Headers...), auth.SessionCookie); got != c.HubSession {
			t.Errorf("%q: %q, want %q", c.Headers, got, c.HubSession)
		}
	}
}

func TestCookiesAsPython(t *testing.T) {
	cases := fromPython(t).SetCookie
	if len(cases) != 4 {
		t.Fatalf("%d cases, want with and without domain and secure", len(cases))
	}
	for _, c := range cases {
		cookies := auth.Cookies{Domain: c.Domain, Secure: c.Secure}
		// Over https the hub's own cookies have the __Host- prefix, and so the path / (see TestHubOnlyCookiesAreHostOnly)
		hostOnly := func(line string) string {
			if !c.Secure {
				return line
			}
			return auth.HostPrefix + strings.Replace(line, "Path=/api", "Path=/", 1)
		}
		wantCookie(t, cookies.Session(value(t, c.Session)), c.Session)
		wantCookie(t, cookies.Manage(value(t, c.Manage)), hostOnly(c.Manage))
		wantCookie(t, cookies.Device(value(t, c.Device)), hostOnly(c.Device))
		wantCookie(t, cookies.RenewMarker(), hostOnly(c.RenewMarker))
		cleared := cookies.Clear()
		want := []string{c.Clear[0], hostOnly(c.Clear[1])}
		if c.Secure {
			// and the old name's goes too
			want = append(want, c.Clear[1])
		}
		if len(cleared) != len(want) {
			t.Fatalf("%d cookies cleared, want %d", len(cleared), len(want))
		}
		for i, line := range want {
			wantCookie(t, cleared[i], line)
		}
	}
}

// Another app on the family's domain (COOKIE_DOMAIN) can set cookies for the hub's address too. One with the __Host-
// prefix only the hub itself can set (and the browser keeps it only Secure, without a domain, for the path /). The
// login stays hub_session, for every app at home: they read it by this name.
func TestHubOnlyCookiesAreHostOnly(t *testing.T) {
	cookies := auth.Cookies{Domain: "local.example.ch", Secure: true}
	for _, c := range []*http.Cookie{cookies.Manage("m"), cookies.Device("d"), cookies.RenewMarker()} {
		if !strings.HasPrefix(c.Name, "__Host-") || c.Domain != "" || c.Path != "/" || !c.Secure || c.Valid() != nil {
			t.Errorf("%s, want a __Host- cookie", c)
		}
	}
	if c := cookies.Session("s"); c.Name != "hub_session" || c.Domain != "local.example.ch" {
		t.Errorf("%s, want hub_session for the domain", c)
	}
	// The old names go when the new ones are set
	for name, path := range map[string]string{"hub_manage": "/api", "hub_device": "/api", "hub_renew_tried": "/"} {
		if c := cookies.Retired(name); c == nil || c.Name != name || c.Path != path || c.MaxAge >= 0 || c.Domain != "" {
			t.Errorf("%s: %v, want its deletion", name, c)
		}
	}
	// Over plain http (development, tests) browsers refuse the prefix: the old names stay
	plain := auth.Cookies{Domain: "local.example.ch"}
	for _, c := range []*http.Cookie{plain.Manage("m"), plain.Device("d"), plain.RenewMarker()} {
		if strings.HasPrefix(c.Name, "__Host-") || c.Path == "/api" && c.Name == "hub_renew_tried" {
			t.Errorf("%s, want the old name", c)
		}
	}
	if c := plain.Retired("hub_manage"); c != nil {
		t.Errorf("%s: the cookie in use would go", c)
	}
}

func parsed(t *testing.T, line string) *http.Cookie {
	t.Helper()
	c, err := http.ParseSetCookie(line)
	if err != nil {
		t.Fatalf("%s: %v", line, err)
	}
	return c
}

func value(t *testing.T, line string) string {
	t.Helper()
	return parsed(t, line).Value
}

// wantCookie compares what a browser makes of the two lines: not the order of the attributes, nor when exactly a cleared
// cookie ended.
func wantCookie(t *testing.T, got *http.Cookie, line string) {
	t.Helper()
	if err := got.Valid(); err != nil {
		t.Errorf("%s: %v", got.Name, err)
	}
	g, w := parsed(t, got.String()), parsed(t, line)
	if g.Expires.IsZero() != w.Expires.IsZero() || g.Expires.After(time.Now()) {
		t.Errorf("%s expires %s, Python's %s", g.Name, g.Expires, w.Expires)
	}
	for _, c := range []*http.Cookie{g, w} {
		c.Raw, c.RawExpires, c.Expires, c.Quoted = "", "", time.Time{}, false
	}
	if !reflect.DeepEqual(g, w) {
		t.Errorf("%s\nwant %s", got, strings.TrimSpace(line))
	}
}
