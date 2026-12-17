package auth

import (
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const (
	// SessionCookie has the session token, for every app at home (the cookie domain). They read it by this name, so it
	// has no prefix: another app on the domain can set it too, but only to a login it has itself (README_DOCKER.md).
	SessionCookie = "hub_session"
	// ManageCookie has the manage token, for the hub alone.
	ManageCookie = "hub_manage"
	// DeviceCookie marks a browser somebody logged in with before: wrong PINs from other devices don't lock it.
	DeviceCookie = "hub_device"
	// RenewMarkerCookie is set when a page load was sent through the hub to renew the login, so a renewal that doesn't
	// take (say, a browser that drops the cookie) costs one detour a day rather than a loop. Its value is "1".
	RenewMarkerCookie = "hub_renew_tried"

	// HostPrefix starts the names of the cookies above but the session's over https. A browser keeps a cookie of such a
	// name only if it is Secure, has the path / and no domain: set by the very address it is sent to, so another app on
	// the family's domain can't plant one. Over plain http (development, tests) browsers refuse it: the names stay
	// without.
	HostPrefix = "__Host-"
)

const (
	deviceLifetime      = 365 * 24 * time.Hour
	renewMarkerLifetime = 24 * time.Hour
)

// Cookie is the value of the request's cookie with this name, "" without one. It reads as the Python backend did
// (Starlette's cookie_parser): of two cookies with one name the last counts, while Go's r.Cookie takes the first, and
// another page on the family's domain can add one.
func Cookie(r *http.Request, name string) string {
	var found string
	for _, header := range r.Header["Cookie"] {
		for part := range strings.SplitSeq(header, ";") {
			key, value, ok := strings.Cut(part, "=")
			if ok && trim(key) == name {
				found = unquote(trim(value))
			}
		}
	}
	return found
}

// trim cuts the white space a header can have.
func trim(s string) string { return strings.Trim(s, " \t") }

var escaped = regexp.MustCompile(`\\([0-3][0-7][0-7]|.)`)

// unquote is Python's http.cookies._unquote: a value in quotes loses them, and in it \" is a quote and \073 the
// character with this octal number.
func unquote(s string) string {
	if len(s) < 2 || s[0] != '"' || s[len(s)-1] != '"' {
		return s
	}
	return escaped.ReplaceAllStringFunc(s[1:len(s)-1], func(match string) string {
		if len(match) == 4 && match[1] < 0x80 {
			if n, err := strconv.ParseUint(match[1:], 8, 8); err == nil {
				return string(rune(n))
			}
		}
		return match[1:]
	})
}

// Cookies makes the hub's cookies. Pages can't read any of them (HttpOnly).
type Cookies struct {
	// Domain is the session cookie's (COOKIE_DOMAIN); empty: the hub's own address only.
	Domain string
	// Secure is off only for plain http in development and tests.
	Secure bool
}

// Name is the name the cookie has: with HostPrefix over https, but the session's.
func (c Cookies) Name(name string) string {
	if c.Secure && name != SessionCookie {
		return HostPrefix + name
	}
	return name
}

// Session is the login for every app at home.
func (c Cookies) Session(token string) *http.Cookie {
	return &http.Cookie{Name: SessionCookie, Value: token, Path: "/", Domain: c.Domain,
		MaxAge: seconds(TokenLifetime), Secure: c.Secure, HttpOnly: true, SameSite: http.SameSiteLaxMode}
}

// Manage is the login's second half, for the hub alone (no domain).
func (c Cookies) Manage(token string) *http.Cookie {
	return c.hubOnly(ManageCookie, token, TokenLifetime)
}

// Device is the known browser's secret. It stays with the hub, so the other apps at home never get it.
func (c Cookies) Device(secret string) *http.Cookie {
	return c.hubOnly(DeviceCookie, secret, deviceLifetime)
}

func (c Cookies) hubOnly(name, value string, lifetime time.Duration) *http.Cookie {
	return &http.Cookie{Name: c.Name(name), Value: value, Path: c.path(name),
		MaxAge: seconds(lifetime), Secure: c.Secure, HttpOnly: true, SameSite: http.SameSiteStrictMode}
}

// RenewMarker is the mark that a renewal was tried today, on the app's address (the gate's answer sets it).
func (c Cookies) RenewMarker() *http.Cookie {
	return &http.Cookie{Name: c.Name(RenewMarkerCookie), Value: "1", Path: "/",
		MaxAge: seconds(renewMarkerLifetime), Secure: c.Secure, HttpOnly: true, SameSite: http.SameSiteLaxMode}
}

// path is where the cookie of this name (without the prefix) is sent: a __Host- cookie must have /; the hub-only ones
// over plain http, as before, only /api.
func (c Cookies) path(name string) string {
	if c.Secure || name == RenewMarkerCookie || name == SessionCookie {
		return "/"
	}
	return "/api"
}

// Retired deletes the cookie of this name (without the prefix) as the hub set it before it had HostPrefix: whoever sets
// the new name sends it along, so a browser keeps no old copy. Nil over plain http, where the name is still in use.
func (c Cookies) Retired(name string) *http.Cookie {
	if !c.Secure || name == SessionCookie {
		return nil
	}
	old := &http.Cookie{Name: name, Path: "/api", Secure: true, HttpOnly: true, SameSite: http.SameSiteStrictMode}
	if name == RenewMarkerCookie {
		old.Path, old.SameSite = "/", http.SameSiteLaxMode
	}
	return expired(old)
}

// Clear ends the login in the browser: the session and manage cookies (and the manage cookie's old name), empty and
// expired. The device stays known.
func (c Cookies) Clear() []*http.Cookie {
	cleared := []*http.Cookie{expired(c.Session("")), expired(c.Manage(""))}
	if old := c.Retired(ManageCookie); old != nil {
		cleared = append(cleared, old)
	}
	return cleared
}

// expired makes the cookie one the browser deletes.
func expired(cookie *http.Cookie) *http.Cookie {
	// Below 0 is how net/http writes "Max-Age=0"
	cookie.Value, cookie.MaxAge, cookie.Expires = "", -1, time.Unix(0, 0)
	return cookie
}

func seconds(d time.Duration) int { return int(d / time.Second) }
