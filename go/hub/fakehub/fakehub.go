// Package fakehub is a stand-in for the family hub in tests: it answers the client's requests (hub.Client.Transport)
// as the hub does, so the app's tests go through the real client (port of family_hub_client/fake.py).
//
// Each person's hub token is "tok-<name>", and Cloudflare Access's token for them from outside "cf-<name>".
package fakehub

import (
	"encoding/json"
	"fmt"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"sync"

	"github.com/frankandreas/family-hub/go/hub"
)

// Token is the person's hub login (the hub_session cookie at home).
func Token(name string) string { return "tok-" + name }

// CloudflareToken is what Cloudflare Access sends as Cf-Access-Jwt-Assertion after the person's e-mail code
// (outside).
func CloudflareToken(name string) string { return "cf-" + name }

// Hub is the hub with the people of one app.
type Hub struct {
	mu       sync.Mutex
	client   *hub.Client
	onChange []func()
	people   map[string]hub.Person
	access   map[string]bool
	renewing map[string]bool
	share    bool
	down     bool
	nextID   int
}

// New makes a fake hub for client and puts itself in the client's place as its Transport. Every change forgets what
// the client and the app kept (onChange, e.g. the app's people cache), so a test sees it at once.
func New(client *hub.Client, onChange ...func()) *Hub {
	h := &Hub{
		client: client, onChange: onChange, nextID: 1,
		people: map[string]hub.Person{}, access: map[string]bool{}, renewing: map[string]bool{},
	}
	client.Transport = h.Transport
	return h
}

// Option changes a person added with Add.
type Option func(*hub.Person, *bool)

func NoAccess() Option         { return func(_ *hub.Person, a *bool) { *a = false } }
func Language(l string) Option { return func(p *hub.Person, _ *bool) { p.Language = l } }
func Color(c string) Option    { return func(p *hub.Person, _ *bool) { p.Color = c } }
func ID(id int) Option         { return func(p *hub.Person, _ *bool) { p.ID = id } }
func Theme(t string) Option    { return func(p *hub.Person, _ *bool) { p.Theme = t } }

// Email gives the person an address (what the hub holds; it reaches the client only after ShareEmails(true)).
func Email(address string) Option { return func(p *hub.Person, _ *bool) { p.Email = address } }

// ShareEmails makes the hub send the key "email" (the address, null when the person has none), as it does for an
// app whose tile shares addresses. Off by default: the key is absent.
func (h *Hub) ShareEmails(share bool) {
	h.mu.Lock()
	h.share = share
	h.mu.Unlock()
	h.changed()
}

// Down makes the hub stop answering (true) or answer again (false).
func (h *Hub) Down(down bool) {
	h.mu.Lock()
	h.down = down
	h.mu.Unlock()
}

// Renewing sets the names whose hub login is in its last week. Not a change the app has to hear about.
func (h *Hub) Renewing(names ...string) {
	h.mu.Lock()
	h.renewing = map[string]bool{}
	for _, n := range names {
		h.renewing[n] = true
	}
	h.mu.Unlock()
}

// Person is what the hub holds about name.
func (h *Hub) Person(name string) (hub.Person, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	p, ok := h.people[name]
	return p, ok
}

func (h *Hub) changed() {
	h.client.Forget(nil)
	for _, forget := range h.onChange {
		forget()
	}
}

// Add puts a person in the hub (with access to the app unless NoAccess) and returns their hub token. The role is
// "PARENT" when empty.
func (h *Hub) Add(name, role string, opts ...Option) string {
	if role == "" {
		role = "PARENT"
	}
	p := hub.Person{Name: name, Role: role, Language: "de", Theme: "aurora"}
	access := true
	for _, opt := range opts {
		opt(&p, &access)
	}
	h.mu.Lock()
	if p.ID == 0 {
		p.ID = h.nextID
	}
	h.nextID = max(h.nextID, p.ID) + 1
	h.people[name] = p
	if access {
		h.access[name] = true
	}
	h.mu.Unlock()
	h.changed()
	return Token(name)
}

func (h *Hub) update(name string, change func(*hub.Person)) {
	h.mu.Lock()
	p, ok := h.people[name]
	if !ok {
		h.mu.Unlock()
		panic("fakehub: no such person: " + name)
	}
	change(&p)
	h.people[name] = p
	h.mu.Unlock()
	h.changed()
}

func (h *Hub) GiveAccess(name string) {
	h.mu.Lock()
	h.access[name] = true
	h.mu.Unlock()
	h.changed()
}

func (h *Hub) RemoveAccess(name string) {
	h.mu.Lock()
	delete(h.access, name)
	h.mu.Unlock()
	h.changed()
}

func (h *Hub) Rename(old, new string) {
	h.mu.Lock()
	p, ok := h.people[old]
	if !ok {
		h.mu.Unlock()
		panic("fakehub: no such person: " + old)
	}
	delete(h.people, old)
	p.Name = new
	h.people[new] = p
	for _, names := range []map[string]bool{h.access, h.renewing} {
		if names[old] {
			delete(names, old)
			names[new] = true
		}
	}
	h.mu.Unlock()
	h.changed()
}

func (h *Hub) SetRole(name, role string) { h.update(name, func(p *hub.Person) { p.Role = role }) }
func (h *Hub) SetLanguage(name, language string) {
	h.update(name, func(p *hub.Person) { p.Language = language })
}
func (h *Hub) SetTheme(name, theme string) { h.update(name, func(p *hub.Person) { p.Theme = theme }) }

// Quiet changes: what a Python test does by assigning to the fake's people or access directly. Neither the client nor
// the app hears about them (no onChange), as with a change in the real hub.

// Edit changes what the hub holds about name.
func (h *Hub) Edit(name string, change func(*hub.Person)) {
	h.mu.Lock()
	defer h.mu.Unlock()
	p, ok := h.people[name]
	if !ok {
		panic("fakehub: no such person: " + name)
	}
	change(&p)
	h.people[name] = p
}

// DiscardAccess takes away name's access to the app.
func (h *Hub) DiscardAccess(name string) {
	h.mu.Lock()
	delete(h.access, name)
	h.mu.Unlock()
}

// Drop removes name from the hub's people.
func (h *Hub) Drop(name string) {
	h.mu.Lock()
	delete(h.people, name)
	h.mu.Unlock()
}

// What the hub answers

// caller is the person the headers log in. Where the request came from decides which login counts: from outside only
// Cloudflare's.
func (h *Hub) caller(headers map[string]string) (hub.Person, bool) {
	var sent string
	known := Token
	if _, outside := headers["Cf-Connecting-Ip"]; outside {
		sent, known = headers["Cf-Access-Jwt-Assertion"], CloudflareToken
	} else if scheme, rest, found := strings.Cut(headers["Authorization"], " "); found && strings.EqualFold(scheme, "bearer") {
		sent = rest
	}
	if sent == "" {
		return hub.Person{}, false
	}
	for name, p := range h.people {
		if known(name) == sent {
			return p, true
		}
	}
	return hub.Person{}, false
}

func personJSON(p hub.Person, share bool) map[string]any {
	var color any
	if p.Color != "" {
		color = p.Color
	}
	out := map[string]any{
		"id": p.ID, "name": p.Name, "role": p.Role, "color": color, "language": p.Language, "theme": p.Theme,
	}
	if share {
		var email any
		if p.Email != "" {
			email = p.Email
		}
		out["email"] = email
	}
	return out
}

var peopleOf = regexp.MustCompile(`^/api/apps/([^/]+)/people$`)

// Transport answers a request as the hub does; it is the client's hub.Transport.
func (h *Hub) Transport(path string, headers map[string]string) (int, []byte, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.down {
		return 0, nil, fmt.Errorf("%w: down", hub.ErrUnavailable)
	}
	status, answer := h.answer(path, headers)
	if answer == nil {
		return status, nil, nil
	}
	body, err := json.Marshal(answer)
	return status, body, err
}

func (h *Hub) answer(path string, headers map[string]string) (int, any) {
	u, err := url.Parse(path)
	if err != nil {
		return 404, nil
	}
	query := u.Query()
	caller, known := h.caller(headers)
	ours := h.client.AppKey()
	if u.Path == "/api/session" {
		if !known {
			return 200, map[string]any{"valid": false, "person": nil}
		}
		_, outside := headers["Cf-Connecting-Ip"]
		answer := map[string]any{
			"valid": true, "person": personJSON(caller, h.share), "renew": !outside && h.renewing[caller.Name],
		}
		if app := query.Get("app"); app != "" {
			answer["access"] = app == ours && h.access[caller.Name]
		}
		return 200, answer
	}
	if m := peopleOf.FindStringSubmatch(u.EscapedPath()); m != nil {
		if !known {
			return 401, nil
		}
		if app, err := url.PathUnescape(m[1]); err != nil || app != ours {
			return 404, nil
		}
		if !h.access[caller.Name] {
			return 403, nil
		}
		listed := make([]hub.Person, 0, len(h.access))
		for name := range h.access {
			listed = append(listed, h.people[name])
		}
		sort.Slice(listed, func(i, j int) bool {
			a, b := strings.ToLower(strings.TrimSpace(listed[i].Name)), strings.ToLower(strings.TrimSpace(listed[j].Name))
			if a != b {
				return a < b
			}
			return listed[i].Name < listed[j].Name
		})
		out := make([]map[string]any, 0, len(listed))
		for _, p := range listed {
			out = append(out, personJSON(p, h.share))
		}
		return 200, out
	}
	return 404, nil
}
