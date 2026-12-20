// Package hub is an app's side of the family hub's login (what family_hub_client is for the Python apps): who is
// logged in, and the people who may use the app.
//
// The hub's login is a token: at home the hub_session cookie, passed to the hub as a Bearer token; from outside
// Cloudflare Access's token, passed on with the visitor's Cf-Connecting-Ip. Neither is ever logged. Session answers
// are kept for a minute, so a "log out everywhere" in the hub counts in the app within a minute. While the hub
// doesn't answer, a login that had access within the last hour keeps it, so a restart of the hub doesn't throw
// everyone out.
package hub

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"
)

const (
	CacheSeconds = 60
	// GraceSeconds is how long a login with access keeps it while the hub doesn't answer (a restart or an update).
	GraceSeconds   = 3600
	TimeoutSeconds = 5
	// MaxRemembered: made-up logins are remembered only while fewer than this many answers are kept, so a flood of
	// them can't fill memory.
	MaxRemembered = 1000
)

// ErrUnavailable means the hub didn't answer, or not as expected: nobody is let in.
var ErrUnavailable = errors.New("hub unavailable")

// Person is someone the hub knows. Color is "" when the person has none. EmailShared is true when the hub shares
// addresses with this app (the key "email" came, with an address or null); Email is then the address, "" when the
// person has none. Without EmailShared, Email is always "".
type Person struct {
	ID          int
	Name        string
	Role        string
	Language    string
	Theme       string
	Color       string
	Email       string
	EmailShared bool
}

// Login is a request's login. At home Token is the hub's token; from outside (OutsideIP: the visitor's
// Cf-Connecting-Ip) it is Cloudflare Access's assertion, which the hub checks against Cloudflare's keys. Where the
// request came from decides which it is, never the token's text.
type Login struct {
	Token     string
	OutsideIP *string
}

// Headers are the request headers that carry the login to the hub.
func (l Login) Headers() map[string]string {
	if l.OutsideIP != nil {
		// With Cf-Connecting-Ip the hub takes only Cloudflare's token, whatever else came along
		return map[string]string{"Cf-Access-Jwt-Assertion": l.Token, "Cf-Connecting-Ip": *l.OutsideIP}
	}
	return map[string]string{"Authorization": "Bearer " + l.Token}
}

// Session says whose login it is (Person nil: no valid login), whether they may use this app, and whether the hub
// login is in its last week (send the browser through the hub once, which renews it).
type Session struct {
	Person *Person
	Access bool
	Renew  bool
}

// Transport is how a request reaches the hub: path with query and headers in, HTTP status and body out. A network
// failure is an error wrapping ErrUnavailable. Tests put fakehub in its place.
type Transport func(path string, headers map[string]string) (status int, body []byte, err error)

type entry struct {
	at      time.Time
	session Session
}

// Client is the hub as one app sees it. Settings are read when used, from HUB_URL (how the backend reaches the hub),
// HUB_PUBLIC_URL (where browsers log in) and HUB_APP_KEY (the app's key in the hub). An empty setting counts as
// unset. The zero Client works: it talks HTTP to the hub.
type Client struct {
	// DefaultAppKey is the app's key at the hub when HUB_APP_KEY is empty.
	DefaultAppKey string
	// Transport replaces the HTTP request to the hub (nil: HTTP with the timeout).
	Transport Transport
	// Now is the clock for the cache and the grace time (nil: time.Now).
	Now func() time.Time
	// Timeout of the default HTTP transport (zero: TimeoutSeconds).
	Timeout time.Duration

	mu      sync.Mutex
	cache   map[string]entry
	granted map[string]entry // the hub's last "valid, with access" per login, for while it doesn't answer
}

func (c *Client) HubURL() string {
	return strings.TrimRight(env("HUB_URL", "http://localhost:8086"), "/")
}

func (c *Client) PublicURL() string {
	if v := env("HUB_PUBLIC_URL", ""); v != "" {
		return strings.TrimRight(v, "/")
	}
	return c.HubURL()
}

// AppKey is the app's key at the hub: HUB_APP_KEY, else DefaultAppKey.
func (c *Client) AppKey() string { return env("HUB_APP_KEY", c.DefaultAppKey) }

// env is the setting from the environment (trimmed), or def when it is empty.
func env(name, def string) string {
	v := os.Getenv(name)
	if v == "" {
		v = def
	}
	return strings.TrimSpace(v)
}

func (c *Client) now() time.Time {
	if c.Now != nil {
		return c.Now()
	}
	return time.Now()
}

func (c *Client) transport() Transport {
	if c.Transport != nil {
		return c.Transport
	}
	return c.http
}

// maxAnswerBytes caps what is read of the hub's answer: a session or the people of a family are a few KB.
const maxAnswerBytes = 1024 * 1024

func (c *Client) http(path string, headers map[string]string) (int, []byte, error) {
	timeout := c.Timeout
	if timeout == 0 {
		timeout = TimeoutSeconds * time.Second
	}
	req, err := http.NewRequest(http.MethodGet, c.HubURL()+path, nil)
	if err != nil {
		return 0, nil, fmt.Errorf("%w: bad address", ErrUnavailable)
	}
	for name, value := range headers {
		req.Header.Set(name, value)
	}
	resp, err := (&http.Client{Timeout: timeout}).Do(req)
	if err != nil {
		// Only the kind of failure: keep messages short and free of request details (the headers carry the login)
		var ue *url.Error
		if errors.As(err, &ue) && ue.Timeout() {
			return 0, nil, fmt.Errorf("%w: timeout", ErrUnavailable)
		}
		return 0, nil, fmt.Errorf("%w: no answer", ErrUnavailable)
	}
	defer resp.Body.Close()
	// One byte more than the cap tells an answer that is too big from one that just fits
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxAnswerBytes+1))
	if err != nil {
		return 0, nil, fmt.Errorf("%w: no answer", ErrUnavailable)
	}
	if len(body) > maxAnswerBytes {
		return 0, nil, fmt.Errorf("%w: answer too big", ErrUnavailable)
	}
	return resp.StatusCode, body, nil
}

type personJSON struct {
	ID       *int        `json:"id"`
	Name     string      `json:"name"`
	Role     string      `json:"role"`
	Color    *string     `json:"color"`
	Language string      `json:"language"`
	Theme    string      `json:"theme"`
	Email    sharedEmail `json:"email"`
}

// sharedEmail tells a key that is absent (not shared) from one that is null (shared, no address).
type sharedEmail struct {
	Shared  bool
	Address string
}

func (e *sharedEmail) UnmarshalJSON(data []byte) error {
	e.Shared = true
	if string(data) == "null" {
		return nil
	}
	return json.Unmarshal(data, &e.Address)
}

func (p personJSON) person() (Person, error) {
	if p.ID == nil {
		return Person{}, fmt.Errorf("%w: person without id", ErrUnavailable)
	}
	person := Person{ID: *p.ID, Name: p.Name, Role: p.Role, Language: p.Language, Theme: p.Theme}
	if p.Color != nil {
		person.Color = *p.Color
	}
	person.EmailShared, person.Email = p.Email.Shared, p.Email.Address
	if person.Language == "" {
		person.Language = "de"
	}
	if person.Theme == "" {
		// "aurora" from a hub that doesn't send one yet
		person.Theme = "aurora"
	}
	return person, nil
}

// FetchSession asks the hub now: the person the login belongs to and whether they may use this app.
func (c *Client) FetchSession(login Login) (Session, error) {
	status, body, err := c.transport()("/api/session?app="+url.QueryEscape(c.AppKey()), login.Headers())
	if err != nil {
		return Session{}, err
	}
	if status != http.StatusOK {
		return Session{}, fmt.Errorf("%w: session answered %d", ErrUnavailable, status)
	}
	if !isJSON(body, '{') {
		return Session{}, fmt.Errorf("%w: session answer unreadable", ErrUnavailable)
	}
	var answer struct {
		Valid  bool        `json:"valid"`
		Person *personJSON `json:"person"`
		Access bool        `json:"access"`
		Renew  bool        `json:"renew"`
	}
	if err := json.Unmarshal(body, &answer); err != nil {
		return Session{}, fmt.Errorf("%w: session answer unreadable", ErrUnavailable)
	}
	if !answer.Valid || answer.Person == nil {
		return Session{}, nil
	}
	person, err := answer.Person.person()
	if err != nil {
		return Session{}, err
	}
	return Session{Person: &person, Access: answer.Access, Renew: answer.Renew}, nil
}

// FetchPeople lists everyone the hub lets use this app; none when the login's person may not ask (no access or no
// login).
func (c *Client) FetchPeople(login Login) ([]Person, error) {
	status, body, err := c.transport()("/api/apps/"+url.PathEscape(c.AppKey())+"/people", login.Headers())
	if err != nil {
		return nil, err
	}
	if status == http.StatusUnauthorized || status == http.StatusForbidden {
		return nil, nil
	}
	if status != http.StatusOK {
		return nil, fmt.Errorf("%w: people answered %d", ErrUnavailable, status)
	}
	if !isJSON(body, '[') {
		return nil, fmt.Errorf("%w: people answer unreadable", ErrUnavailable)
	}
	var items []personJSON
	if err := json.Unmarshal(body, &items); err != nil {
		return nil, fmt.Errorf("%w: people answer unreadable", ErrUnavailable)
	}
	people := make([]Person, 0, len(items))
	for _, item := range items {
		person, err := item.person()
		if err != nil {
			return nil, err
		}
		people = append(people, person)
	}
	return people, nil
}

// isJSON is true when body starts with open: Python takes only an object (session) or a list (people), not null.
func isJSON(body []byte, open byte) bool {
	body = bytes.TrimSpace(body)
	return len(body) > 0 && body[0] == open
}

// Key is how the client keeps a login: a hash of where it came from and the token, never the token itself. The
// app uses it too, to remember something per login (auth's forced refreshes).
func Key(login Login) string {
	kind := "home"
	if login.OutsideIP != nil {
		kind = "outside"
	}
	sum := sha256.Sum256([]byte(kind + ":" + login.Token))
	return hex.EncodeToString(sum[:])
}

// Session is FetchSession, kept for CacheSeconds per login (keyed by a hash, never the token itself). Kept: a valid
// login with access, and no hub login at all (a made-up cookie costs no hub call on every request; such a token never
// becomes valid). Not kept: "no access", so someone given access a moment ago gets in at once; and "no login" from
// outside, which may be an address confirmed a moment ago or a hub that couldn't check Cloudflare's token.
//
// When the hub doesn't answer, a login it last answered "valid, with access" within GraceSeconds keeps that answer,
// without Renew (sending the browser to a hub that is down would strand it); any other login gets ErrUnavailable.
// Only logins the hub confirmed are kept this way, so made-up ones can't fill memory. Nothing can be changed in the
// hub while it is down, so no logout or lost access is missed.
func (c *Client) Session(login Login) (Session, error) {
	k := Key(login)
	now := c.now()
	c.mu.Lock()
	c.ready()
	for stale, e := range c.cache {
		if now.Sub(e.at) >= CacheSeconds*time.Second {
			delete(c.cache, stale)
		}
	}
	for stale, e := range c.granted {
		if now.Sub(e.at) >= GraceSeconds*time.Second {
			delete(c.granted, stale)
		}
	}
	if e, ok := c.cache[k]; ok {
		c.mu.Unlock()
		return e.session, nil
	}
	c.mu.Unlock()

	found, err := c.FetchSession(login)
	if err != nil {
		if !errors.Is(err, ErrUnavailable) {
			return Session{}, err
		}
		c.mu.Lock()
		granted, ok := c.granted[k]
		c.mu.Unlock()
		if !ok {
			return Session{}, err
		}
		kept := granted.session
		kept.Renew = false
		return kept, nil
	}

	c.mu.Lock()
	defer c.mu.Unlock()
	c.ready()
	var keep bool
	if found.Person != nil {
		keep = found.Access
	} else {
		keep = login.OutsideIP == nil && len(c.cache) < MaxRemembered
	}
	if keep {
		c.cache[k] = entry{now, found}
	}
	if found.Person != nil && found.Access {
		c.granted[k] = entry{now, found}
	} else {
		// The hub answered otherwise (logged out, access taken away): nothing left to fall back on
		delete(c.granted, k)
	}
	return found, nil
}

// ready makes the maps; the caller holds c.mu. They are never set to nil again, so a Forget while the hub is asked
// can't leave Session writing into nothing.
func (c *Client) ready() {
	if c.cache == nil {
		c.cache, c.granted = map[string]entry{}, map[string]entry{}
	}
}

// Forget drops the kept answers for one login (logging out), or all of them when login is nil (tests).
func (c *Client) Forget(login *Login) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.ready()
	if login == nil {
		clear(c.cache)
		clear(c.granted)
		return
	}
	k := Key(*login)
	delete(c.cache, k)
	delete(c.granted, k)
}
