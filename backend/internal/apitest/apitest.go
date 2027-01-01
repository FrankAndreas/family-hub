// Package apitest is the shared setup of the API tests: a fresh hub per test, browsers with their own cookies, people
// and tiles, and a Cloudflare whose key the tests have. Requests go straight into the handler. Invented people only:
// the repository is public.
package apitest

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"log/slog"
	"math/big"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"

	"github.com/frankandreas/family-hub/backend/internal/api"
	"github.com/frankandreas/family-hub/backend/internal/auth"
	"github.com/frankandreas/family-hub/backend/internal/config"
	"github.com/frankandreas/family-hub/backend/internal/db"
	"github.com/frankandreas/family-hub/backend/internal/db/q"
	"github.com/frankandreas/family-hub/backend/internal/family"
	"github.com/frankandreas/family-hub/backend/internal/keys"
	"github.com/frankandreas/family-hub/backend/internal/mailer"
	"github.com/frankandreas/family-hub/backend/internal/pins"
	"github.com/frankandreas/family-hub/backend/internal/pytext"
	"github.com/frankandreas/family-hub/backend/internal/wall"
)

// The parent every test starts with, and the PIN of everybody added without one.
const (
	Admin     = "Admin"
	AdminPIN  = "1234"
	PersonPIN = "5678"
)

// pinCost is bcrypt's lowest: the real one makes every PIN in a test take a quarter of a second.
const pinCost = 4

// Cloudflare Access of the tests: the team, the hub's application, another one that counts too, and the key's id.
const (
	CFTeam     = "family.cloudflareaccess.com"
	CFAudience = "aud-of-the-hub"
	CFAppsAud  = "aud-of-the-apps"
	CFKeyID    = "test-kid"
)

// Access is the environment that switches Cloudflare Access on.
var Access = map[string]string{"CF_TEAM_DOMAIN": CFTeam, "CF_AUDIENCE": CFAudience + ", " + CFAppsAud}

// MailsOn is the environment that switches mails on; they land in World.Mails instead of at Resend.
var MailsOn = map[string]string{
	"RESEND_API_KEY": "test", "MAIL_FROM": "hub@example.org", "HUB_PUBLIC_URL": "https://home.local.example.ch",
}

// Headers are request headers; an empty value leaves out one a Device sends by itself.
type Headers map[string]string

var (
	// Tunnel marks a request as coming through the Cloudflare tunnel.
	Tunnel = Headers{auth.TunnelHeader: "203.0.113.7"}
	// NoAppHeader is a change another page on the family's domain made the browser send.
	NoAppHeader = Headers{auth.AppHeader: ""}
)

// Outside is a request through the tunnel with this Cloudflare token.
func Outside(token string) Headers {
	return Headers{auth.TunnelHeader: "203.0.113.7", auth.CloudflareHeader: token}
}

// browser names the embedded Device otherwise than World's method.
type browser = Device

// World is one test's hub. It is used as its first browser (the Device in it).
type World struct {
	*browser
	DB       *sql.DB
	Settings config.Settings
	Key      *keys.Key
	Auth     *auth.Auth
	Pins     *pins.Pins
	Mailer   *mailer.Mailer
	Weather  *wall.Weather
	Events   *wall.Events
	Today    *wall.Today
	Photos   *wall.Photos
	Handler  http.Handler

	t    *testing.T
	logs lockedBuffer

	mu      sync.Mutex
	now     time.Time
	fetched []string
	mails   []mailer.Mail
	noMail  error
}

// New is a hub as freshly installed, with the parent Admin (PIN 1234) and these settings on top of the tests' own.
func New(t *testing.T, env map[string]string) *World {
	t.Helper()
	dir := t.TempDir()
	own := map[string]string{
		"DATABASE_URL":      "sqlite:///" + filepath.Join(dir, "hub.db"),
		"DATA_DIR":          dir,
		"INITIAL_ADMIN_PIN": AdminPIN,
		"DEFAULT_LANGUAGE":  "de",
		"COOKIE_INSECURE":   "1",
		// The name the requests go to (home): the hub's own
		"ALLOWED_HOSTS": "home.local.example.ch",
	}
	settings, err := config.FromEnv(func(name string) string {
		if value, ok := env[name]; ok {
			return value
		}
		return own[name]
	})
	if err != nil {
		t.Fatal(err)
	}
	w := &World{t: t, Settings: settings}
	before := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&w.logs, nil)))
	t.Cleanup(func() { slog.SetDefault(before) })

	if w.DB, err = db.Open(settings.DatabaseURL); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { w.DB.Close() })
	if err := db.Setup(w.DB); err != nil {
		t.Fatal(err)
	}
	if w.Key, err = keys.Load(settings.DataDir); err != nil {
		t.Fatal(err)
	}
	if _, _, err := family.SeedAdmin(t.Context(), w.DB, settings.InitialAdminPIN, pinCost); err != nil {
		t.Fatal(err)
	}
	w.Auth = auth.New(w.DB, w.Key, settings, w.Now)
	w.Auth.Cloudflare.Fetch = w.cloudflareKeys
	w.Pins = pins.New(w.DB, w.Now, pinCost)
	w.Mailer = mailer.New(settings)
	w.Mailer.Send = w.TakeMail
	w.Weather = wall.NewWeather()
	w.Weather.Fetch = func(context.Context, string) ([]byte, error) {
		return nil, errors.New("the tests don't ask Open-Meteo")
	}
	w.Events = wall.NewEvents(settings.PlannerURL)
	w.Today = wall.NewToday(settings.ChoresURL, settings.MealsURL, settings.WallKey)
	w.Photos = wall.NewPhotos(settings.PhotoDir, settings.DataDir)
	w.Handler = api.New(api.Deps{
		DB: w.DB, Settings: settings, Key: w.Key, Auth: w.Auth, Pins: w.Pins, Mailer: w.Mailer, Now: w.Now,
		Weather: w.Weather, Events: w.Events, Today: w.Today, Photos: w.Photos,
	})
	w.browser = w.Device()
	return w
}

// Browser is the hub's first browser, the one World is used as.
func (w *World) Browser() *Device { return w.browser }

// SetNow fixes the hub's clock at this time; call it again to move it. Until then the clock is the real one.
func (w *World) SetNow(at time.Time) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.now = at
}

// Now is the hub's clock.
func (w *World) Now() time.Time {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.now.IsZero() {
		return time.Now()
	}
	return w.now
}

// Logs is what was logged since the hub started.
func (w *World) Logs() string { return w.logs.String() }

type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// Person is somebody to add. Without more than a name: an active child.
type Person struct {
	Name, Email, Color string
	// PIN is PersonPIN when empty.
	PIN      string
	Parent   bool
	Inactive bool
}

// AddPerson puts the person straight into the database.
func (w *World) AddPerson(p Person) q.Person {
	w.t.Helper()
	if p.PIN == "" {
		p.PIN = PersonPIN
	}
	hash, err := pins.HashPIN(p.PIN, pinCost)
	if err != nil {
		w.t.Fatal(err)
	}
	role := family.Child
	if p.Parent {
		role = family.Parent
	}
	text := func(s string) sql.NullString { return sql.NullString{String: s, Valid: s != ""} }
	added, err := q.New(w.DB).AddPerson(context.Background(), q.AddPersonParams{
		Name: p.Name, NameKey: pytext.NameKey(p.Name), Email: text(pytext.Casefold(p.Email)), PinHash: hash,
		Role: role, Active: !p.Inactive, Color: text(p.Color), CreatedAt: db.Time{Time: w.Now()},
	})
	if err != nil {
		w.t.Fatal(err)
	}
	return added
}

// Person is the person with this name as stored now.
func (w *World) Person(name string) q.Person {
	w.t.Helper()
	found, err := q.New(w.DB).PersonByNameKey(context.Background(), pytext.NameKey(name))
	if err != nil {
		w.t.Fatalf("%s: %v", name, err)
	}
	return found
}

// Tile is an app to add.
type Tile struct {
	// Key names the app and its address: "budget" is Budget at https://budget.local.example.ch.
	Key string
	// CFAudience is the app's own Cloudflare application, if any.
	CFAudience string
}

// AddTile puts the app straight into the database, for these people, and returns its id.
func (w *World) AddTile(tile Tile, people ...q.Person) int64 {
	w.t.Helper()
	w.Exec(`INSERT INTO tiles (name, icon, local_url, position, app_key, share_email, cf_audience)
		VALUES (?, '', ?, 0, ?, 0, nullif(?, ''))`,
		strings.ToUpper(tile.Key[:1])+tile.Key[1:], "https://"+tile.Key+".local.example.ch", tile.Key, tile.CFAudience)
	var id int64
	if err := w.DB.QueryRow("SELECT id FROM tiles WHERE app_key = ?", tile.Key).Scan(&id); err != nil {
		w.t.Fatal(err)
	}
	for _, p := range people {
		w.Exec("INSERT INTO tile_access (tile_id, person_id) VALUES (?, ?)", id, p.ID)
	}
	return id
}

// Exec changes the database behind the hub's back.
func (w *World) Exec(query string, args ...any) {
	w.t.Helper()
	if _, err := w.DB.Exec(query, args...); err != nil {
		w.t.Fatal(err)
	}
}

// CloudflareKey plays Cloudflare Access: its public half is what Cloudflare publishes.
var CloudflareKey = sync.OnceValue(NewRSAKey)

// NewRSAKey is a key nobody else has.
func NewRSAKey() *rsa.PrivateKey {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		panic(err)
	}
	return key
}

// CloudflareKeys is Cloudflare's answer with its public keys: the tests' key under this id.
func CloudflareKeys(kid string) []byte {
	public := CloudflareKey().PublicKey
	b64 := base64.RawURLEncoding.EncodeToString
	answer, err := json.Marshal(map[string]any{"keys": []map[string]string{{
		"kty": "RSA", "alg": "RS256", "use": "sig", "kid": kid,
		"n": b64(public.N.Bytes()), "e": b64(big.NewInt(int64(public.E)).Bytes()),
	}}})
	if err != nil {
		panic(err)
	}
	return answer
}

func (w *World) cloudflareKeys(_ context.Context, url string) ([]byte, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.fetched = append(w.fetched, url)
	return CloudflareKeys(CFKeyID), nil
}

// Fetched is where Cloudflare's keys were fetched from, each time.
func (w *World) Fetched() []string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return slices.Clone(w.fetched)
}

// TakeMail plays Resend: it keeps the mail for Mails, or fails as FailMails says.
func (w *World) TakeMail(mail mailer.Mail) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.noMail != nil {
		return w.noMail
	}
	w.mails = append(w.mails, mail)
	return nil
}

// FailMails makes every mail from now on fail with this error.
func (w *World) FailMails(err error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.noMail = err
}

// Mails are the mails sent so far. They go out after the answer: this waits for them.
func (w *World) Mails() []mailer.Mail {
	w.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if !w.Mailer.Wait(ctx) {
		w.t.Fatal("the mails don't go out")
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	return slices.Clone(w.mails)
}

// LastLink is the token in the last mail, whose link opens this page of the hub ("reset-pin", "confirm-email").
func (w *World) LastLink(page string) string {
	w.t.Helper()
	mails := w.Mails()
	if len(mails) == 0 {
		w.t.Fatal("no mail")
	}
	return LinkToken(w.t, page, mails[len(mails)-1].Text)
}

// LinkToken is the token of the link to this page in a text. It sits after "#": browsers never send that part, so no
// access log on the way holds it (security review 2026-10-30).
func LinkToken(t *testing.T, page, text string) string {
	t.Helper()
	found := regexp.MustCompile(`https://home\.local\.example\.ch/` + page + `#token=([A-Za-z0-9_-]+)`).FindStringSubmatch(text)
	if found == nil {
		t.Fatalf("no link to %s in %q", page, text)
	}
	return found[1]
}

// CloudflareClaims are what Cloudflare says about the person with this address, for an hour. `set` changes claims; nil
// leaves one out.
func (w *World) CloudflareClaims(email string, set ...jwt.MapClaims) jwt.MapClaims {
	claims := jwt.MapClaims{
		"email": email, "aud": []string{CFAudience}, "iss": "https://" + CFTeam, "exp": w.Now().Add(time.Hour).Unix(),
	}
	for _, changes := range set {
		for name, value := range changes {
			if claims[name] = value; value == nil {
				delete(claims, name)
			}
		}
	}
	return claims
}

// CloudflareToken is CloudflareClaims as Cloudflare signs them.
func (w *World) CloudflareToken(email string, set ...jwt.MapClaims) string {
	w.t.Helper()
	return Sign(w.t, jwt.SigningMethodRS256, CloudflareKey(), CFKeyID, w.CloudflareClaims(email, set...))
}

// Sign is a token with these claims.
func Sign(t *testing.T, method jwt.SigningMethod, key any, kid string, claims jwt.Claims) string {
	t.Helper()
	token := jwt.NewWithClaims(method, claims)
	token.Header["kid"] = kid
	signed, err := token.SignedString(key)
	if err != nil {
		t.Fatal(err)
	}
	return signed
}

// home is the hub's address at home; cookies for local.example.ch come back to it.
const home = "https://home.local.example.ch"

// Device is a browser: it keeps its own cookies and sends the header the hub's pages send.
type Device struct {
	w   *World
	jar *cookiejar.Jar
}

// Device is another browser, which shares nothing with the others.
func (w *World) Device() *Device {
	jar, _ := cookiejar.New(nil) // never fails
	return &Device{w: w, jar: jar}
}

// Login logs the person in on this device, with their first PIN unless another is given.
func (d *Device) Login(name string, pin ...string) *Response {
	d.w.t.Helper()
	if len(pin) == 0 {
		if pin = []string{PersonPIN}; name == Admin {
			pin = []string{AdminPIN}
		}
	}
	answer := d.TryLogin(name, pin[0])
	if answer.Status != http.StatusOK {
		d.w.t.Fatalf("%s can't log in: %d %s", name, answer.Status, answer.Body)
	}
	return answer
}

// TryLogin is the hub's answer to this name and PIN.
func (d *Device) TryLogin(name, pin string) *Response {
	d.w.t.Helper()
	return d.Call(http.MethodPost, "/api/login", map[string]string{"name": name, "pin": pin})
}

// Cookie is the value of the browser's cookie, "" without one.
func (d *Device) Cookie(name string) string {
	for _, cookie := range d.jar.Cookies(address("/api/")) {
		if cookie.Name == name {
			return cookie.Value
		}
	}
	return ""
}

// SetCookie gives the browser this cookie instead of the one it has; "" takes it away.
func (d *Device) SetCookie(name, value string) {
	// Where the hub sets it (auth.Cookies), or the browser would have two
	cookie := &http.Cookie{Name: name, Value: value, Path: "/api"}
	switch {
	case name == auth.SessionCookie:
		cookie.Path, cookie.Domain = "/", d.w.Settings.CookieDomain
	case strings.HasPrefix(name, auth.HostPrefix), name == auth.RenewMarkerCookie:
		cookie.Path = "/"
	}
	if value == "" {
		cookie.MaxAge = -1
	}
	d.jar.SetCookies(address("/api/"), []*http.Cookie{cookie})
}

func address(path string) *url.URL {
	u, err := url.Parse(home + path)
	if err != nil {
		panic(err)
	}
	return u
}

// Get is Call with GET and no body.
func (d *Device) Get(path string, headers ...Headers) *Response {
	d.w.t.Helper()
	return d.Call(http.MethodGet, path, nil, headers...)
}

// Call sends a request and keeps the cookies of its answer. The body goes as JSON; nil is none, and a string goes as it
// is.
func (d *Device) Call(method, path string, body any, headers ...Headers) *Response {
	d.w.t.Helper()
	return d.Do(d.Request(method, path, body, headers...))
}

// Request is the request Call sends, for tests that change it before Do.
func (d *Device) Request(method, path string, body any, headers ...Headers) *http.Request {
	d.w.t.Helper()
	var content []byte
	switch body := body.(type) {
	case nil:
	case string:
		content = []byte(body)
	default:
		var err error
		if content, err = json.Marshal(body); err != nil {
			d.w.t.Fatal(err)
		}
	}
	r := httptest.NewRequest(method, home+path, bytes.NewReader(content))
	r.Header.Set(auth.AppHeader, auth.AppHeaderValue)
	if body != nil {
		r.Header.Set("Content-Type", "application/json")
	}
	for _, cookie := range d.jar.Cookies(r.URL) {
		r.AddCookie(cookie)
	}
	for _, more := range headers {
		for name, value := range more {
			if r.Header.Set(name, value); value == "" {
				r.Header.Del(name)
			}
		}
	}
	return r
}

// Do sends the request and keeps the cookies of its answer.
func (d *Device) Do(r *http.Request) *Response {
	rec := httptest.NewRecorder()
	d.w.Handler.ServeHTTP(rec, r)
	answer := rec.Result()
	d.jar.SetCookies(r.URL, answer.Cookies())
	return &Response{t: d.w.t, Status: rec.Code, Header: answer.Header, Body: rec.Body.Bytes()}
}

// Response is an answer of the hub.
type Response struct {
	t      *testing.T
	Status int
	Header http.Header
	Body   []byte
}

// Decode reads the JSON body into v.
func (r *Response) Decode(v any) {
	r.t.Helper()
	if err := json.Unmarshal(r.Body, v); err != nil {
		r.t.Fatalf("answer %d is not the JSON expected (%v): %s", r.Status, err, r.Body)
	}
}

// JSON is the body as a JSON object.
func (r *Response) JSON() (found map[string]any) {
	r.t.Helper()
	r.Decode(&found)
	return found
}

// Detail is an error's code, or the code with its values.
func (r *Response) Detail() any {
	r.t.Helper()
	return r.JSON()["detail"]
}

// Want fails the test unless the answer has this status and, with a code, is this error.
func (r *Response) Want(status int, code string) {
	r.t.Helper()
	if r.Status != status || code != "" && r.Detail() != code {
		r.t.Errorf("answered %d %s, want %d %s", r.Status, r.Body, status, code)
	}
}

// Cookies are the cookies the answer sets, by name.
func (r *Response) Cookies() map[string]*http.Cookie {
	found := map[string]*http.Cookie{}
	for _, cookie := range (&http.Response{Header: r.Header}).Cookies() {
		found[cookie.Name] = cookie
	}
	return found
}

// SetCookie is the answer's header that sets this cookie, "" without one.
func (r *Response) SetCookie(name string) string {
	for _, header := range r.Header["Set-Cookie"] {
		if strings.HasPrefix(header, name+"=") {
			return header
		}
	}
	return ""
}
