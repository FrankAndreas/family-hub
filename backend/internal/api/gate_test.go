package api_test

import (
	"bytes"
	"fmt"
	"io"
	"net"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"

	"github.com/frankandreas/family-hub/backend/internal/api"
	"github.com/frankandreas/family-hub/backend/internal/apitest"
	"github.com/frankandreas/family-hub/backend/internal/auth"
	"github.com/frankandreas/family-hub/backend/internal/db/q"
)

// The gate in front of an app that has no hub login of its own (Caddy forward_auth): who is asking, and may they.

const (
	gate    = "/api/apps/chat/forward-auth"
	hubHome = "https://home.local.example.ch"
)

var (
	page = apitest.Headers{
		"Accept": "text/html,application/xhtml+xml", "X-Forwarded-Method": "GET", "X-Forwarded-Uri": "/c/abc?x=1",
	}
	hubURL = map[string]string{"HUB_PUBLIC_URL": hubHome}
)

// chat is a hub with the app Chat for Lena, and Lena logged in.
func chat(t *testing.T, env map[string]string) (*apitest.World, q.Person) {
	t.Helper()
	w := apitest.New(t, env)
	lena := w.AddPerson(apitest.Person{Name: "Lena"})
	w.AddTile(apitest.Tile{Key: "chat"}, lena)
	w.Login("Lena")
	return w, lena
}

// wantText is an answer of the gate that lets nobody in: plain text, and no word about who is asking.
func wantText(t *testing.T, got *apitest.Response, status int, text string) {
	t.Helper()
	if got.Status != status || string(got.Body) != text || got.Header.Get("Content-Type") != "text/plain; charset=utf-8" {
		t.Errorf("%d %q (%s), want %d %q", got.Status, got.Body, got.Header.Get("Content-Type"), status, text)
	}
	for _, name := range []string{"X-Hub-User", "X-Hub-Name", "X-Hub-Theme", "Location", "Set-Cookie"} {
		if value := got.Header[name]; value != nil {
			t.Errorf("%d with %s %q", got.Status, name, value)
		}
	}
}

// wantViaHub is the way through the hub to this page.
func wantViaHub(t *testing.T, got *apitest.Response, target string) {
	t.Helper()
	want := hubHome + "/?next=" + strings.ReplaceAll(url.QueryEscape(target), "+", "%20")
	if got.Status != 302 || got.Header.Get("Location") != want || len(got.Body) != 0 || got.Header["X-Hub-User"] != nil {
		t.Errorf("%d to %s, want %s", got.Status, got.Header.Get("Location"), want)
	}
}

func TestALoggedInPersonWithAccess(t *testing.T) {
	w, lena := chat(t, map[string]string{"COOKIE_DOMAIN": "local.example.ch"})
	got := w.Get(gate)
	if got.Status != 200 || len(got.Body) != 0 || got.Header.Get("X-Hub-Name") != "Lena" ||
		got.Header.Get("X-Hub-User") != fmt.Sprintf("person-%d@local.example.ch", lena.ID) {
		t.Errorf("%d %q %v", got.Status, got.Body, got.Header)
	}
}

func TestWithoutCookieDomain(t *testing.T) {
	w, lena := chat(t, nil)
	if got := w.Get(gate).Header.Get("X-Hub-User"); got != fmt.Sprintf("person-%d@hub.local", lena.ID) {
		t.Errorf("%q", got)
	}
}

func TestOpenWebUIsOwnBearerIsIgnored(t *testing.T) {
	w, lena := chat(t, nil)
	w.Get(gate, bearer("garbage")).Want(200, "")
	// A Bearer is never a login here, not even a valid hub token
	wantText(t, w.Device().Get(gate, bearer(sessionToken(t, w, lena))), 401, "Nicht angemeldet.")
}

func TestNoAccess(t *testing.T) {
	w, _ := chat(t, hubURL)
	w.AddPerson(apitest.Person{Name: "Max"})
	max := w.Device()
	max.Login("Max")
	wantText(t, max.Get(gate), 403, "Kein Zugriff auf diese App.")
	// The hub would send him straight back, again and again
	wantText(t, max.Get(gate, page), 403, "Kein Zugriff auf diese App.")
}

func TestUnknownKey(t *testing.T) {
	w, _ := chat(t, hubURL)
	wantText(t, w.Get("/api/apps/nope/forward-auth", page), 404, "Unbekannte App.")
}

func TestNotLoggedIn(t *testing.T) {
	w, _ := chat(t, nil)
	wantText(t, w.Device().Get(gate), 401, "Nicht angemeldet.")
}

func TestEndedLogins(t *testing.T) {
	w, _ := chat(t, nil)
	for _, end := range []func(){
		func() {
			// The page forgets the cookie, a copy of it stays
			token := w.Cookie(auth.SessionCookie)
			w.Call("POST", "/api/logout", nil).Want(200, "")
			w.SetCookie(auth.SessionCookie, token)
		},
		func() { w.Exec("UPDATE people SET token_version = token_version + 1") },
		func() { w.Exec("UPDATE people SET active = 0") },
	} {
		w.Login("Lena")
		w.Get(gate).Want(200, "")
		end()
		wantText(t, w.Get(gate), 401, "Nicht angemeldet.")
	}
}

func TestFromOutside(t *testing.T) {
	w := apitest.New(t, apitest.Access)
	mama := w.AddPerson(apitest.Person{Name: "Mama", Parent: true, Email: "mama@example.ch"})
	w.AddTile(apitest.Tile{Key: "chat"}, mama)
	got := w.Get(gate, apitest.Outside(w.CloudflareToken("mama@example.ch")))
	if got.Status != 200 || got.Header.Get("X-Hub-User") != fmt.Sprintf("person-%d@hub.local", mama.ID) {
		t.Errorf("%d %v", got.Status, got.Header)
	}
	// Through the tunnel a hub login counts for nothing
	w.Login("Mama")
	wantText(t, w.Get(gate, apitest.Tunnel), 401, "Nicht angemeldet.")
	// ... and at home Cloudflare's
	atHome := apitest.Headers{auth.CloudflareHeader: w.CloudflareToken("mama@example.ch")}
	wantText(t, w.Device().Get(gate, atHome), 401, "Nicht angemeldet.")
}

func TestOutsideWithTheTilesOwnAudience(t *testing.T) {
	w := apitest.New(t, apitest.Access)
	audience := strings.Repeat("c", 64)
	w.AddTile(apitest.Tile{Key: "chat", CFAudience: audience},
		w.AddPerson(apitest.Person{Name: "Mama", Parent: true, Email: "mama@example.ch"}))
	w.Get(gate, apitest.Outside(w.CloudflareToken("mama@example.ch"))).Want(401, "")
	own := w.CloudflareToken("mama@example.ch", jwt.MapClaims{"aud": []string{audience}})
	w.Get(gate, apitest.Outside(own)).Want(200, "")
}

// used tells whether anybody's use of an app is noted.
func used(t *testing.T, w *apitest.World) (used bool) {
	t.Helper()
	if err := w.DB.QueryRow("SELECT count(last_used_at) > 0 FROM tile_access").Scan(&used); err != nil {
		t.Fatal(err)
	}
	return used
}

func TestCountsAsUse(t *testing.T) {
	w, _ := chat(t, nil)
	if used(t, w) {
		t.Error("used before")
	}
	w.Get(gate).Want(200, "")
	if !used(t, w) {
		t.Error("not noted")
	}
}

func TestNamesOutsideLatin1(t *testing.T) {
	w := apitest.New(t, nil)
	w.AddTile(apitest.Tile{Key: "chat"}, w.AddPerson(apitest.Person{Name: "Mia 🌸"}), w.AddPerson(apitest.Person{Name: "🌸"}))
	w.Login("Mia 🌸")
	if got := w.Get(gate).Header.Get("X-Hub-Name"); got != "Mia" {
		t.Errorf("%q", got)
	}
	w.Login("🌸")
	if got := w.Get(gate); got.Status != 200 || got.Header["X-Hub-Name"] != nil || got.Header.Get("X-Hub-User") == "" {
		t.Errorf("%d %v", got.Status, got.Header)
	}
}

func TestTheGateSendsLatin1(t *testing.T) {
	w := apitest.New(t, nil)
	jurg := w.AddPerson(apitest.Person{Name: "Jürg"})
	w.AddTile(apitest.Tile{Key: "chat"}, jurg)
	server := httptest.NewServer(w.Handler)
	defer server.Close()
	conn, err := net.Dial("tcp", server.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	fmt.Fprintf(conn, "GET %s HTTP/1.1\r\nHost: hub\r\nCookie: %s=%s\r\nConnection: close\r\n\r\n",
		gate, auth.SessionCookie, sessionToken(t, w, jurg))
	answer, err := io.ReadAll(conn)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.HasPrefix(answer, []byte("HTTP/1.1 200 ")) || !bytes.Contains(answer, []byte("\r\nX-Hub-Name: J\xfcrg\r\n")) {
		t.Errorf("%q", answer)
	}
}

func TestTextsFollowTheDefaultLanguage(t *testing.T) {
	for language, texts := range map[string][3]string{
		"de": {"Unbekannte App.", "Nicht angemeldet.", "Kein Zugriff auf diese App."},
		"en": {"Unknown app.", "Not logged in.", "No access to this app."},
	} {
		w := apitest.New(t, map[string]string{"DEFAULT_LANGUAGE": language})
		wantText(t, w.Get(gate), 404, texts[0])
		w.AddTile(apitest.Tile{Key: "chat"})
		wantText(t, w.Get(gate), 401, texts[1])
		w.Login(apitest.Admin)
		wantText(t, w.Get(gate), 403, texts[2])
	}
}

// What Python's header_name makes of them
func TestNamesDropControlCharacters(t *testing.T) {
	for name, want := range map[string]string{
		"Li\r\nX-Evil: 1": "LiX-Evil: 1", "\x7f\x00": "", "Jürg": "J\xfcrg", "  Mia\x1c": "Mia", "ſA": "A", "🌸": "",
		"\u0085Jürg \u009f": "J\xfcrg\xa0\x9f",
	} {
		if got := api.HeaderName(name); got != want {
			t.Errorf("%q: %q, want %q", name, got, want)
		}
	}
}

func TestAPageLoadWithoutLoginGoesToTheHub(t *testing.T) {
	w, _ := chat(t, hubURL)
	wantViaHub(t, w.Device().Get(gate, page), "https://chat.local.example.ch/c/abc?x=1")
}

func TestNoRedirectForFetchesPostsOrWithoutHubURL(t *testing.T) {
	w, _ := chat(t, hubURL)
	nobody := w.Device()
	for _, other := range []apitest.Headers{
		{"Accept": "application/json"}, {"Accept": ""}, {"X-Forwarded-Method": "POST"}, {"Upgrade": "websocket"},
	} {
		wantText(t, nobody.Get(gate, page, other), 401, "Nicht angemeldet.")
	}
	// Without the header it is the gate's own method, which is GET; an empty one is another
	wantViaHub(t, nobody.Get(gate, page, apitest.Headers{"X-Forwarded-Method": ""}), "https://chat.local.example.ch/c/abc?x=1")
	r := nobody.Request("GET", gate, nil, page)
	r.Header["X-Forwarded-Method"] = []string{""}
	wantText(t, nobody.Do(r), 401, "Nicht angemeldet.")

	without, _ := chat(t, nil)
	wantText(t, without.Device().Get(gate, page), 401, "Nicht angemeldet.")
}

func TestNoRedirectFromOutside(t *testing.T) {
	env := map[string]string{"HUB_PUBLIC_URL": hubHome}
	for name, value := range apitest.Access {
		env[name] = value
	}
	w, _ := chat(t, env)
	wantText(t, w.Get(gate, page, apitest.Tunnel), 401, "Nicht angemeldet.")

	// Whoever is let in by Cloudflare isn't sent through the hub, though their hub cookie is in its last week
	start := time.Now().Truncate(time.Second)
	w.SetNow(start)
	mama := w.AddPerson(apitest.Person{Name: "Mama", Parent: true, Email: "mama@example.ch"})
	w.Exec("INSERT INTO tile_access (tile_id, person_id) SELECT id, ? FROM tiles", mama.ID)
	w.Login("Mama")
	w.SetNow(start.Add(auth.TokenLifetime - 7*24*time.Hour + time.Minute))
	got := w.Get(gate, page, apitest.Outside(w.CloudflareToken("mama@example.ch")))
	if got.Status != 200 || got.Header.Get("Location") != "" || got.SetCookie(auth.RenewMarkerCookie) != "" {
		t.Errorf("%d %v, want 200 without a redirect or a mark", got.Status, got.Header)
	}
}

// Over https the mark is __Host-hub_renew_tried on the app's address, which another app on the family's domain can't
// set: one under the old name (planted, to stop every renewal) doesn't count.
func TestTheRenewalMarkIsTheHubsOwn(t *testing.T) {
	w, _ := chat(t, map[string]string{"HUB_PUBLIC_URL": hubHome, "COOKIE_INSECURE": ""})
	start := time.Now().Truncate(time.Second)
	w.SetNow(start)
	w.Login("Lena")
	w.SetNow(start.Add(auth.TokenLifetime - 7*24*time.Hour + time.Minute))
	w.SetCookie(auth.RenewMarkerCookie, "1")
	got := w.Get(gate, page)
	wantViaHub(t, got, "https://chat.local.example.ch/c/abc?x=1")
	if cookie := got.SetCookie("__Host-hub_renew_tried"); cookie != "__Host-hub_renew_tried=1; Path=/; Max-Age=86400; HttpOnly; Secure; SameSite=Lax" {
		t.Errorf("cookie %q", cookie)
	}
	if old := got.Cookies()[auth.RenewMarkerCookie]; old == nil || old.MaxAge >= 0 {
		t.Errorf("%v, want the old name deleted", old)
	}
	w.SetCookie("__Host-hub_renew_tried", "1")
	if got = w.Get(gate, page); got.Status != 200 {
		t.Errorf("%d %v, want straight through with the mark", got.Status, got.Header)
	}
}

func TestNextStaysOnTheChat(t *testing.T) {
	w, _ := chat(t, hubURL)
	nobody := w.Device()
	for uri, path := range map[string]string{
		"https://evil.example/x": "/", "//evil.example/x": "/", "": "/", "@evil.example": "/", ".evil.example": "/",
		"/\\evil.example": "/\\evil.example", "/%C3%BC": "/%C3%BC", "/a b~(x)!'*&c=d#e": "/a b~(x)!'*&c=d#e",
		// Python reads a header's bytes as Latin-1
		"/ü": "/Ã¼",
	} {
		wantViaHub(t, nobody.Get(gate, page, apitest.Headers{"X-Forwarded-Uri": uri}), "https://chat.local.example.ch"+path)
	}
	// Only the address of the tile's URL counts
	for local, base := range map[string]string{
		"https://chat.example.ch:8443/sub/?x": "https://chat.example.ch:8443", "http://localhost:3000": "http://localhost:3000",
		"https://chat.example.ch?x": "https://chat.example.ch", "https://chat.example.ch#x/y": "https://chat.example.ch",
	} {
		w.Exec("UPDATE tiles SET local_url = ?", local)
		wantViaHub(t, nobody.Get(gate, page), base+"/c/abc?x=1")
	}
	// What Python's RedirectResponse makes of an address no header may have as it is
	odd, _ := chat(t, map[string]string{"HUB_PUBLIC_URL": "https://bücher.example.ch/a%20\"b"})
	want := "https://b%C3%BCcher.example.ch/a%20%22b/?next=https%3A%2F%2Fchat.local.example.ch%2Fc%2Fabc%3Fx%3D1"
	if got := odd.Device().Get(gate, page).Header.Get("Location"); got != want {
		t.Errorf("%s, want %s", got, want)
	}
}

func TestALoginInItsLastWeekGoesThroughTheHubOnce(t *testing.T) {
	w, lena := chat(t, hubURL)
	start := time.Now().Truncate(time.Second)
	w.SetNow(start)
	w.Login("Lena")
	// A fresh login: straight through, nothing set
	if got := w.Get(gate, page); got.Status != 200 || got.Header["Set-Cookie"] != nil {
		t.Errorf("%d %v", got.Status, got.Header)
	}
	w.SetNow(start.Add(auth.TokenLifetime - 7*24*time.Hour + time.Minute))
	// A fetch isn't sent away
	w.Get(gate, page, apitest.Headers{"Accept": "application/json"}).Want(200, "")
	w.Exec("UPDATE tile_access SET last_used_at = NULL")
	got := w.Get(gate, page)
	wantViaHub(t, got, "https://chat.local.example.ch/c/abc?x=1")
	if cookie := got.SetCookie(auth.RenewMarkerCookie); cookie != "hub_renew_tried=1; Path=/; Max-Age=86400; HttpOnly; SameSite=Lax" {
		t.Errorf("cookie %q", cookie)
	}
	if !used(t, w) {
		t.Error("not noted as use")
	}
	// The browser sends the mark now
	got = w.Get(gate, page)
	if got.Status != 200 || got.Header.Get("X-Hub-User") != fmt.Sprintf("person-%d@hub.local", lena.ID) {
		t.Errorf("%d %v", got.Status, got.Header)
	}
}

func TestSendsThePersonsTheme(t *testing.T) {
	w, _ := chat(t, nil)
	w.Exec("UPDATE people SET theme = 'pastel'")
	if got := w.Get(gate).Header.Get("X-Hub-Theme"); got != "pastel" {
		t.Errorf("%q", got)
	}
}

func TestSendsTheDefaultThemeWhenNonePicked(t *testing.T) {
	w, _ := chat(t, nil)
	if got := w.Get(gate).Header.Get("X-Hub-Theme"); got != "aurora" {
		t.Errorf("%q", got)
	}
}

func TestNoThemeWithoutAccess(t *testing.T) {
	w, _ := chat(t, nil)
	w.Exec("DELETE FROM tile_access")
	if got := w.Get(gate); got.Status != 403 || got.Header["X-Hub-Theme"] != nil {
		t.Errorf("%d %v", got.Status, got.Header)
	}
}
