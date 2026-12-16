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
		wantCookie(t, cookies.Session(value(t, c.Session)), c.Session)
		wantCookie(t, cookies.Manage(value(t, c.Manage)), c.Manage)
		wantCookie(t, cookies.Device(value(t, c.Device)), c.Device)
		wantCookie(t, cookies.RenewMarker(), c.RenewMarker)
		cleared := cookies.Clear()
		if len(cleared) != len(c.Clear) {
			t.Fatalf("%d cookies cleared, want %d", len(cleared), len(c.Clear))
		}
		for i, line := range c.Clear {
			wantCookie(t, cleared[i], line)
		}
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
