package api

import (
	"cmp"
	"context"
	"fmt"
	"net/http"
	"strings"

	"github.com/danielgtaylor/huma/v2"

	"github.com/frankandreas/family-hub/backend/internal/auth"
	"github.com/frankandreas/family-hub/backend/internal/db/q"
	"github.com/frankandreas/family-hub/backend/internal/family"
	"github.com/frankandreas/family-hub/backend/internal/pytext"
)

// gateOutput is an answer in plain text. Headers that are "" aren't sent.
type gateOutput struct {
	Status      int
	ContentType string   `header:"Content-Type"`
	HubUser     string   `header:"X-Hub-User"`
	HubName     string   `header:"X-Hub-Name"`
	HubTheme    string   `header:"X-Hub-Theme"`
	Location    string   `header:"Location"`
	SetCookie   []string `header:"Set-Cookie"`
	Body        []byte
}

func plainText(status int, text string) *gateOutput {
	return &gateOutput{Status: status, ContentType: "text/plain; charset=utf-8", Body: []byte(text)}
}

// gateTexts are what the gate says, by DEFAULT_LANGUAGE.
var gateTexts = map[string]struct{ login, access, app string }{
	"de": {"Nicht angemeldet.", "Kein Zugriff auf diese App.", "Unbekannte App."},
	"en": {"Not logged in.", "No access to this app.", "Unknown app."},
}

// registerGate adds the gate in front of an app that has no hub login of its own (Caddy forward_auth): who is asking, and
// may they. Caddy asks on every request; the answer's headers say who it is (X-Hub-User, X-Hub-Name) and their theme
// (X-Hub-Theme), which the app trusts because only the gate can reach it.
func (s *server) registerGate() {
	register(s, throughGate, huma.Operation{
		OperationID: "forward-auth", Method: http.MethodGet, Path: "/api/apps/{key}/forward-auth",
	}, func(ctx context.Context, in *appInput) (*gateOutput, error) {
		r, texts := request(ctx), gateTexts[s.Settings.DefaultLanguage]
		tile, known, err := family.AppByKey(ctx, s.DB, in.Key)
		if err != nil {
			return nil, err
		}
		if !known {
			return plainText(http.StatusNotFound, texts.app), nil
		}
		// No Bearer, unlike appLogin: the app behind the gate sends its own Authorization header, which must never count as a
		// hub login
		p, valid, err := s.Auth.Person(r, tile.CfAudience.String)
		if err != nil {
			return nil, err
		}
		// From outside Cloudflare Access does the login, and the hub can't help
		canGoToHub := !auth.Outside(r) && s.Settings.HubPublicURL != "" && pageLoad(r)
		if !valid {
			if canGoToHub {
				return s.viaHub(tile, r), nil
			}
			return plainText(http.StatusUnauthorized, texts.login), nil
		}
		access, err := family.UseApp(ctx, s.DB, tile.ID, p.ID, s.Now())
		if err != nil {
			return nil, err
		}
		if !access {
			return plainText(http.StatusForbidden, texts.access), nil
		}
		if canGoToHub && auth.Cookie(r, auth.RenewMarkerCookie) == "" && s.Auth.EndsSoon(auth.Cookie(r, auth.SessionCookie)) {
			// The hub renews a login that comes to it (auth.Renew) and sends the browser straight back
			out, header := s.viaHub(tile, r), http.Header{}
			s.Auth.MarkRenewal(header)
			out.SetCookie = header["Set-Cookie"]
			return out, nil
		}
		out := plainText(http.StatusOK, "")
		// The person's theme is for an app that shows the family look without a login of its own (Brick Tidy)
		out.HubUser, out.HubName, out.HubTheme = s.hubUser(p), headerName(p.Name), theme(p)
		return out, nil
	})
}

// hubUser is a stable address for the app's own accounts: the id never changes, a name or e-mail address may.
func (s *server) hubUser(p q.Person) string {
	return fmt.Sprintf("person-%d@%s", p.ID, cmp.Or(s.Settings.CookieDomain, "hub.local"))
}

// headerName is the name as an HTTP header can carry it, in Latin-1 bytes without control characters; "" if nothing is
// left.
func headerName(name string) string {
	kept := pytext.Strip(strings.Map(func(c rune) rune {
		if c < ' ' || c == 0x7f || c > 0xff {
			return -1
		}
		return c
	}, name))
	latin1 := make([]byte, 0, len(kept))
	for _, c := range kept {
		latin1 = append(latin1, byte(c))
	}
	return string(latin1)
}

// pageLoad tells whether a browser opens a page, the one request that can follow a redirect to the hub and come back.
func pageLoad(r *http.Request) bool {
	method := r.Method
	if sent := r.Header["X-Forwarded-Method"]; len(sent) > 0 {
		method = sent[0]
	}
	_, upgrade := r.Header["Upgrade"]
	return method == http.MethodGet && strings.Contains(r.Header.Get("Accept"), "text/html") && !upgrade
}

// viaHub sends the browser to the hub, which sends it back to the page it wanted.
func (s *server) viaHub(tile q.Tile, r *http.Request) *gateOutput {
	next := backTo(tile.LocalUrl, r.Header.Get("X-Forwarded-Uri"))
	// The second time escapes only what no address may have, in HUB_PUBLIC_URL
	location := quote(s.Settings.HubPublicURL+"/?next="+quote(next, ""), ":/%#?=@[]!$&'()*+,;")
	return &gateOutput{Status: http.StatusFound, Location: location}
}

// backTo is the page to return to after the hub: on the app's own address (the hub only sends people back to the
// family's domain, and the forwarded URI comes from the browser), so only its path is taken from the request.
func backTo(localURL, forwardedURI string) string {
	scheme, rest, _ := strings.Cut(localURL, "://")
	if end := strings.IndexAny(rest, "/?#"); end >= 0 {
		rest = rest[:end]
	}
	path := "/"
	if strings.HasPrefix(forwardedURI, "/") && !strings.HasPrefix(forwardedURI, "//") {
		// As Python reads a header: each byte is a character
		var text strings.Builder
		for _, b := range []byte(forwardedURI) {
			text.WriteRune(rune(b))
		}
		path = text.String()
	}
	return scheme + "://" + rest + path
}

// quote is Python's urllib.parse.quote: every byte escaped but letters, digits, "_.-~" and those in safe.
func quote(s, safe string) string {
	var out strings.Builder
	for _, b := range []byte(s) {
		switch {
		case 'a' <= b && b <= 'z', 'A' <= b && b <= 'Z', '0' <= b && b <= '9', strings.IndexByte("_.-~"+safe, b) >= 0:
			out.WriteByte(b)
		default:
			fmt.Fprintf(&out, "%%%02X", b)
		}
	}
	return out.String()
}
