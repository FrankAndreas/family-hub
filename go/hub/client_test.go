package hub_test

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/frankandreas/family-hub/go/hub"
	"github.com/frankandreas/family-hub/go/hub/fakehub"
)

const outsideIP = "203.0.113.7"

func outside(token string) hub.Login {
	ip := outsideIP
	return hub.Login{Token: token, OutsideIP: &ip}
}

func home(token string) hub.Login { return hub.Login{Token: token} }

// clock is a settable clock: no test sleeps.
type clock struct{ t time.Time }

func (c *clock) now() time.Time          { return c.t }
func (c *clock) advance(d time.Duration) { c.t = c.t.Add(d) }

func setup() (*hub.Client, *fakehub.Hub, *clock) {
	clk := &clock{t: time.Unix(1000, 0)}
	client := &hub.Client{DefaultAppKey: "survey", Now: clk.now}
	return client, fakehub.New(client), clk
}

func clearSettings(t *testing.T) {
	t.Helper()
	for _, name := range []string{"HUB_URL", "HUB_PUBLIC_URL", "HUB_APP_KEY"} {
		t.Setenv(name, "")
	}
}

func counting(client *hub.Client) *int {
	calls := 0
	inner := client.Transport
	client.Transport = func(path string, headers map[string]string) (int, []byte, error) {
		calls++
		return inner(path, headers)
	}
	return &calls
}

func TestConstants(t *testing.T) {
	if hub.CacheSeconds != 60 || hub.GraceSeconds != 3600 || hub.TimeoutSeconds != 5 || hub.MaxRemembered != 1000 {
		t.Fatal("constants differ from family_hub_client")
	}
}

func TestLoginHeaders(t *testing.T) {
	got := home("tok").Headers()
	if len(got) != 1 || got["Authorization"] != "Bearer tok" {
		t.Fatalf("home headers: %v", got)
	}
	got = outside("cf").Headers()
	if len(got) != 2 || got["Cf-Access-Jwt-Assertion"] != "cf" || got["Cf-Connecting-Ip"] != outsideIP {
		t.Fatalf("outside headers (no Authorization): %v", got)
	}
}

func TestTheKeyIsAHashAndTellsHomeFromOutside(t *testing.T) {
	k := hub.Key(home("secret-token"))
	if strings.Contains(k, "secret-token") || len(k) != 64 {
		t.Fatalf("key %q", k)
	}
	if k == hub.Key(outside("secret-token")) {
		t.Fatal("the same token at home and from outside must be two logins")
	}
}

func TestWhatTheClientKeeps(t *testing.T) {
	client, fake, _ := setup()
	calls := counting(client)
	lena := home(fake.Add("Lena", "CHILD"))
	max := home(fake.Add("Max", "CHILD", fakehub.NoAccess()))

	asks := func(login hub.Login) int {
		before := *calls
		if _, err := client.Session(login); err != nil {
			t.Fatal(err)
		}
		return *calls - before
	}
	pair := func(login hub.Login) [2]int { return [2]int{asks(login), asks(login)} }

	// A valid login with access, and a made-up one at home: asked once a minute
	if got := pair(lena); got != [2]int{1, 0} {
		t.Fatalf("lena %v", got)
	}
	if got := pair(home("made-up")); got != [2]int{1, 0} {
		t.Fatalf("made-up %v", got)
	}
	// "No access" (maybe given a moment later) and "not logged in" from outside: always
	if got := pair(max); got != [2]int{1, 1} {
		t.Fatalf("no access %v", got)
	}
	if got := pair(outside("made-up")); got != [2]int{1, 1} {
		t.Fatalf("outside no login %v", got)
	}
	// The same token from outside is another login
	if got := asks(outside(fakehub.CloudflareToken("Lena"))); got != 1 {
		t.Fatalf("outside lena %d", got)
	}
	client.Forget(&lena)
	if got := asks(lena); got != 1 {
		t.Fatalf("after forget %d", got)
	}
}

func TestAnswersAreKeptForAMinute(t *testing.T) {
	client, fake, clk := setup()
	calls := counting(client)
	lena := home(fake.Add("Lena", "CHILD"))
	client.Session(lena)
	clk.advance(hub.CacheSeconds*time.Second - time.Nanosecond)
	client.Session(lena)
	if *calls != 1 {
		t.Fatalf("calls within the minute: %d", *calls)
	}
	clk.advance(time.Nanosecond)
	client.Session(lena)
	if *calls != 2 {
		t.Fatalf("calls after the minute: %d", *calls)
	}
}

func TestAHubThatIsDownKeepsLoginsWithAccessForAWhile(t *testing.T) {
	client, fake, clk := setup()
	lena := home(fake.Add("Lena", "CHILD"))
	max := home(fake.Add("Max", "CHILD", fakehub.NoAccess()))
	fake.Renewing("Lena")
	if s, _ := client.Session(lena); !s.Renew {
		t.Fatal("lena should be told to renew")
	}
	client.Session(max)
	fake.Down(true)

	// Past the minute the hub is asked again and doesn't answer: Lena keeps her access, without the trip to the hub
	clk.advance(hub.CacheSeconds * time.Second)
	kept, err := client.Session(lena)
	if err != nil || kept.Person == nil || kept.Person.Name != "Lena" || !kept.Access || kept.Renew {
		t.Fatalf("kept %+v, %v", kept, err)
	}
	// Nobody else gets in: neither a login without access, nor one the hub never confirmed
	for _, login := range []hub.Login{max, home("made-up"), outside(fakehub.CloudflareToken("Lena"))} {
		if _, err := client.Session(login); !errors.Is(err, hub.ErrUnavailable) {
			t.Fatalf("%v: want ErrUnavailable, got %v", login.Headers(), err)
		}
	}
	// Not for longer than the grace time since the hub last confirmed it
	clk.t = time.Unix(1000, 0).Add(hub.GraceSeconds * time.Second)
	if _, err := client.Session(lena); !errors.Is(err, hub.ErrUnavailable) {
		t.Fatalf("after the grace: %v", err)
	}
}

func TestWhatTheHubAnsweredLastEndsTheGrace(t *testing.T) {
	client, fake, clk := setup()
	lena := home(fake.Add("Lena", "CHILD"))
	client.Session(lena)
	// Access taken away (behind the client's back, so only the hub's next answer tells it), then the hub goes down
	fake.RemoveAccess("Lena")
	clk.advance(hub.CacheSeconds * time.Second)
	if s, _ := client.Session(lena); s.Access {
		t.Fatal("access should be gone")
	}
	fake.Down(true)
	if _, err := client.Session(lena); !errors.Is(err, hub.ErrUnavailable) {
		t.Fatalf("lost access must end the grace: %v", err)
	}
	// Logging out forgets the grace too
	fake.Down(false)
	fake.GiveAccess("Lena")
	client.Session(lena)
	client.Forget(&lena)
	fake.Down(true)
	if _, err := client.Session(lena); !errors.Is(err, hub.ErrUnavailable) {
		t.Fatalf("forget must end the grace: %v", err)
	}
}

func TestOnlyMaxRememberedMadeUpLoginsAreKept(t *testing.T) {
	client, fake, _ := setup()
	lena := home(fake.Add("Lena", "CHILD"))
	for i := range hub.MaxRemembered + 50 {
		if _, err := client.Session(home("made-up-" + string(rune('a'+i%26)) + time.Duration(i).String())); err != nil {
			t.Fatal(err)
		}
	}
	if cached, granted := client.Kept(); cached != hub.MaxRemembered || granted != 0 {
		t.Fatalf("kept %d answers, %d graces", cached, granted)
	}
	// A real login with access is still kept when the bound is reached
	client.Session(lena)
	if cached, granted := client.Kept(); cached != hub.MaxRemembered+1 || granted != 1 {
		t.Fatalf("kept %d answers, %d graces", cached, granted)
	}
}

func TestTheFakeTellsTheAppWhatChanged(t *testing.T) {
	client := &hub.Client{DefaultAppKey: "survey"}
	forgotten := 0
	fake := fakehub.New(client, func() { forgotten++ })
	lena := home(fake.Add("Lena", "CHILD"))
	session := func(login hub.Login) hub.Person {
		s, err := client.Session(login)
		if err != nil || s.Person == nil {
			t.Fatalf("session: %+v, %v", s, err)
		}
		return *s.Person
	}
	if session(lena).Role != "CHILD" {
		t.Fatal("role")
	}
	before := forgotten
	fake.SetRole("Lena", "PARENT")
	if session(lena).Role != "PARENT" || forgotten == before {
		t.Fatal("role change not seen or not announced")
	}
	fake.SetLanguage("Lena", "en")
	if session(lena).Language != "en" {
		t.Fatal("language")
	}
	fake.SetTheme("Lena", "daely")
	if session(lena).Theme != "daely" {
		t.Fatal("theme")
	}
	fake.Rename("Lena", "Lea")
	if session(home(fakehub.Token("Lea"))).Name != "Lea" {
		t.Fatal("rename")
	}
	fake.Down(true)
	if _, err := client.Session(lena); !errors.Is(err, hub.ErrUnavailable) {
		t.Fatalf("down: %v", err)
	}
}

func TestTheFakeSetsATheme(t *testing.T) {
	_, fake, _ := setup()
	fake.Add("Lena", "")
	fake.Add("Mia", "", fakehub.Theme("daely"))
	lena, _ := fake.Person("Lena")
	if lena.Theme != "aurora" || lena.Role != "PARENT" {
		t.Fatalf("defaults: %+v", lena)
	}
	fake.SetTheme("Lena", "daely")
	lena, _ = fake.Person("Lena")
	mia, _ := fake.Person("Mia")
	if lena.Theme != "daely" || mia.Theme != "daely" {
		t.Fatalf("themes %q %q", lena.Theme, mia.Theme)
	}
}

func TestTheFakeAnswersAsTheHubDoes(t *testing.T) {
	client, fake, _ := setup()
	clearSettings(t)
	t.Setenv("HUB_APP_KEY", "budget")
	fake.Add("Mama", "PARENT", fakehub.Color("#f59e0b"), fakehub.ID(5))
	fake.Add("anna", "CHILD", fakehub.ID(2))
	fake.Add("Lena", "CHILD", fakehub.ID(9))
	fake.Add("Max", "CHILD", fakehub.NoAccess())
	fake.Renewing("Lena")
	mama, max := home(fakehub.Token("Mama")), home(fakehub.Token("Max"))

	// The list is by name, regardless of case and ids
	people, err := client.FetchPeople(mama)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, p := range people {
		names = append(names, p.Name)
	}
	if strings.Join(names, ",") != "anna,Lena,Mama" || people[2].Color != "#f59e0b" || people[0].ID != 2 {
		t.Fatalf("people %+v", people)
	}
	// No access: nothing; no login: nothing
	for _, login := range []hub.Login{max, home("made-up"), outside(fakehub.Token("Mama"))} {
		if got, err := client.FetchPeople(login); err != nil || got != nil {
			t.Fatalf("%v: %v, %v", login.Headers(), got, err)
		}
	}
	// Renew only at home; from outside Cloudflare's token counts, a hub token there counts for nothing
	if s, _ := client.FetchSession(home(fakehub.Token("Lena"))); !s.Renew || !s.Access || s.Person.ID != 9 {
		t.Fatalf("lena at home: %+v", s)
	}
	if s, _ := client.FetchSession(outside(fakehub.CloudflareToken("Lena"))); s.Renew || s.Person == nil {
		t.Fatalf("lena outside: %+v", s)
	}
	if s, _ := client.FetchSession(outside(fakehub.Token("Lena"))); s.Person != nil {
		t.Fatalf("hub token from outside: %+v", s)
	}
	// Someone else's app: no access to it; its people are not found
	status, body, err := fake.Transport("/api/session?app=nope", mama.Headers())
	if err != nil || status != 200 || !strings.Contains(string(body), `"access":false`) {
		t.Fatalf("other app: %d %s %v", status, body, err)
	}
	if status, _, _ := fake.Transport("/api/apps/nope/people", mama.Headers()); status != 404 {
		t.Fatalf("people of another app: %d", status)
	}
	if status, _, _ := fake.Transport("/api/elsewhere", mama.Headers()); status != 404 {
		t.Fatalf("unknown path: %d", status)
	}
}

// httpHub is a hub on a real port: answers what `answers` holds for the path, and keeps the headers it got.
type httpHub struct {
	mu      sync.Mutex
	answers map[string]answer
	seen    []http.Header
}

type answer struct {
	status int
	body   string
}

func newHTTPHub(t *testing.T, answers map[string]answer) *httpHub {
	t.Helper()
	h := &httpHub{answers: answers}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h.mu.Lock()
		h.seen = append(h.seen, r.Header.Clone())
		a, ok := h.answers[r.URL.RequestURI()]
		h.mu.Unlock()
		if !ok {
			a = answer{404, "{}"}
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(a.status)
		w.Write([]byte(a.body))
	}))
	t.Cleanup(server.Close)
	clearSettings(t)
	t.Setenv("HUB_URL", server.URL+"/")
	return h
}

func (h *httpHub) last() http.Header {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.seen[len(h.seen)-1]
}

func sessionBody(person map[string]any) string {
	b, _ := json.Marshal(map[string]any{"valid": true, "person": person, "access": true})
	return string(b)
}

func TestTheClientOverHTTP(t *testing.T) {
	person := map[string]any{"id": 7, "name": "Lena", "role": "CHILD", "color": nil, "language": "en", "theme": "daely"}
	h := newHTTPHub(t, map[string]answer{
		"/api/session?app=survey": {200, sessionBody(person)},
		"/api/apps/survey/people": {403, `{"detail": "no_access"}`},
	})
	client := &hub.Client{DefaultAppKey: "survey"}
	found, err := client.FetchSession(home("tok"))
	if err != nil {
		t.Fatal(err)
	}
	if found.Person.Language != "en" || found.Renew || found.Person.Color != "" {
		t.Fatalf("found %+v", found.Person)
	}
	// The client passes on themes the hub knows, even ones this client's app doesn't have yet
	if found.Person.Theme != "daely" || !found.Access {
		t.Fatalf("theme/access %+v", found)
	}
	if h.last().Get("Authorization") != "Bearer tok" {
		t.Fatalf("headers %v", h.last())
	}
	if _, err := client.FetchSession(outside("cf")); err != nil {
		t.Fatal(err)
	}
	seen := h.last()
	if seen.Get("Authorization") != "" || seen.Get("Cf-Access-Jwt-Assertion") != "cf" || seen.Get("Cf-Connecting-Ip") != outsideIP {
		t.Fatalf("outside headers %v", seen)
	}
	if people, err := client.FetchPeople(home("tok")); err != nil || people != nil {
		t.Fatalf("403 on people: %v, %v", people, err)
	}
	// The app's key from its setting
	t.Setenv("HUB_APP_KEY", "money")
	if _, err := client.FetchSession(home("tok")); !errors.Is(err, hub.ErrUnavailable) || !strings.Contains(err.Error(), "404") {
		t.Fatalf("other key: %v", err)
	}
	// Not the hub's JSON
	t.Setenv("HUB_APP_KEY", "")
	h.mu.Lock()
	h.answers["/api/session?app=survey"] = answer{200, "<html>"}
	h.mu.Unlock()
	if _, err := client.FetchSession(home("tok")); !errors.Is(err, hub.ErrUnavailable) {
		t.Fatalf("html: %v", err)
	}
	// No hub at all, and the error says nothing about the login
	t.Setenv("HUB_URL", "http://127.0.0.1:9")
	_, err = client.FetchSession(home("secret-token"))
	if !errors.Is(err, hub.ErrUnavailable) || strings.Contains(err.Error(), "secret-token") {
		t.Fatalf("no hub: %v", err)
	}
}

func TestPeopleOverHTTPAreReadAsTheHubSendsThem(t *testing.T) {
	newHTTPHub(t, map[string]answer{
		"/api/apps/survey/people": {200, `[{"id": 1, "name": "Mia", "role": "PARENT", "color": "#123456"}, {"id": 2, "name": "Lena", "role": "CHILD", "language": "en", "theme": "daely"}]`},
	})
	people, err := (&hub.Client{DefaultAppKey: "survey"}).FetchPeople(home("tok"))
	want := []hub.Person{
		{ID: 1, Name: "Mia", Role: "PARENT", Language: "de", Theme: "aurora", Color: "#123456"},
		{ID: 2, Name: "Lena", Role: "CHILD", Language: "en", Theme: "daely"},
	}
	if err != nil || len(people) != 2 || people[0] != want[0] || people[1] != want[1] {
		t.Fatalf("people %+v, %v", people, err)
	}
}

func TestAnOlderHubWithoutThemes(t *testing.T) {
	person := map[string]any{"id": 7, "name": "Lena", "role": "CHILD", "color": nil, "language": "en"}
	newHTTPHub(t, map[string]answer{"/api/session?app=survey": {200, sessionBody(person)}})
	found, err := (&hub.Client{DefaultAppKey: "survey"}).FetchSession(home("tok"))
	if err != nil || found.Person.Theme != "aurora" {
		t.Fatalf("%+v, %v", found, err)
	}
}

func TestTheClientGivesUpAfterTheTimeout(t *testing.T) {
	release := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-release:
		case <-r.Context().Done():
		}
	}))
	t.Cleanup(server.Close)
	t.Cleanup(func() { close(release) })
	clearSettings(t)
	t.Setenv("HUB_URL", server.URL)
	client := &hub.Client{DefaultAppKey: "survey", Timeout: 50 * time.Millisecond}
	start := time.Now()
	_, err := client.FetchSession(home("secret-token"))
	if !errors.Is(err, hub.ErrUnavailable) || strings.Contains(err.Error(), "secret-token") {
		t.Fatalf("timeout: %v", err)
	}
	if time.Since(start) > 2*time.Second {
		t.Fatalf("took %v", time.Since(start))
	}
}

func TestTheAddressesFromTheSettings(t *testing.T) {
	client := &hub.Client{DefaultAppKey: "survey"}
	clearSettings(t)
	if client.HubURL() != "http://localhost:8086" || client.PublicURL() != "http://localhost:8086" || client.AppKey() != "survey" {
		t.Fatalf("defaults %q %q %q", client.HubURL(), client.PublicURL(), client.AppKey())
	}
	t.Setenv("HUB_URL", "http://192.0.2.5:8086/")
	t.Setenv("HUB_PUBLIC_URL", "https://home.local.example.ch/")
	if client.HubURL() != "http://192.0.2.5:8086" || client.PublicURL() != "https://home.local.example.ch" {
		t.Fatalf("set %q %q", client.HubURL(), client.PublicURL())
	}
	t.Setenv("HUB_PUBLIC_URL", "")
	if client.PublicURL() != "http://192.0.2.5:8086" {
		t.Fatalf("public defaults to the hub URL: %q", client.PublicURL())
	}
}

func TestForgettingEverythingWhileTheHubIsAsked(t *testing.T) {
	client, fake, _ := setup()
	lena := home(fake.Add("Lena", "CHILD"))
	inner := client.Transport
	client.Transport = func(path string, headers map[string]string) (int, []byte, error) {
		client.Forget(nil) // a change in the fake, while the request is on its way
		return inner(path, headers)
	}
	for _, login := range []hub.Login{lena, home("made-up")} {
		if _, err := client.Session(login); err != nil {
			t.Fatalf("%v", err)
		}
	}
	if s, err := client.Session(lena); err != nil || !s.Access {
		t.Fatalf("%+v, %v", s, err)
	}
}

func TestTheGraceEndsAtTheHour(t *testing.T) {
	client, fake, clk := setup()
	lena := home(fake.Add("Lena", "CHILD"))
	client.Session(lena)
	fake.Down(true)
	clk.advance(hub.GraceSeconds*time.Second - time.Nanosecond)
	if s, err := client.Session(lena); err != nil || !s.Access {
		t.Fatalf("one nanosecond before the hour: %+v, %v", s, err)
	}
}

func TestAnAnswerThatIsNotAnObjectOrListIsUnavailable(t *testing.T) {
	client := &hub.Client{DefaultAppKey: "survey", Transport: func(path string, _ map[string]string) (int, []byte, error) {
		return 200, []byte("null"), nil
	}}
	if _, err := client.FetchSession(home("tok")); !errors.Is(err, hub.ErrUnavailable) {
		t.Fatalf("session null: %v", err)
	}
	if _, err := client.FetchPeople(home("tok")); !errors.Is(err, hub.ErrUnavailable) {
		t.Fatalf("people null: %v", err)
	}
	client.Transport = func(string, map[string]string) (int, []byte, error) { return 200, []byte(`{"valid": false}`), nil }
	if _, err := client.FetchPeople(home("tok")); !errors.Is(err, hub.ErrUnavailable) {
		t.Fatalf("people object: %v", err)
	}
}

// A hub's answer is read up to a cap (1 MiB): a bigger one is no answer, instead of memory the NAS doesn't have.
func TestAnAnswerOverTheCapIsUnavailable(t *testing.T) {
	big := `[{"id": 1, "name": "` + strings.Repeat("a", 1024*1024) + `", "role": "PARENT"}]`
	newHTTPHub(t, map[string]answer{"/api/apps/k/people": {200, big}})
	t.Setenv("HUB_APP_KEY", "k")
	client := &hub.Client{DefaultAppKey: "survey"}
	if _, err := client.FetchPeople(home("tok")); !errors.Is(err, hub.ErrUnavailable) {
		t.Fatalf("err = %v, want ErrUnavailable", err)
	}
}

func TestAppKeyFromTheEnvironmentOrTheDefault(t *testing.T) {
	c := &hub.Client{DefaultAppKey: "inventory"}
	t.Setenv("HUB_APP_KEY", "")
	if got := c.AppKey(); got != "inventory" {
		t.Errorf("default: %q", got)
	}
	t.Setenv("HUB_APP_KEY", " other ")
	if got := c.AppKey(); got != "other" {
		t.Errorf("from the environment: %q", got)
	}
}

func TestPersonEmailShared(t *testing.T) {
	person := map[string]any{"id": 7, "name": "Mia", "role": "PARENT", "email": "mia@example.org"}
	newHTTPHub(t, map[string]answer{
		"/api/session?app=survey": {200, sessionBody(person)},
		"/api/apps/survey/people": {200, `[{"id": 7, "name": "Mia", "role": "PARENT", "email": "mia@example.org"}]`},
	})
	client := &hub.Client{DefaultAppKey: "survey"}
	found, err := client.FetchSession(home("tok"))
	if err != nil || !found.Person.EmailShared || found.Person.Email != "mia@example.org" {
		t.Fatalf("session %+v, %v", found.Person, err)
	}
	people, err := client.FetchPeople(home("tok"))
	if err != nil || len(people) != 1 || !people[0].EmailShared || people[0].Email != "mia@example.org" {
		t.Fatalf("people %+v, %v", people, err)
	}
}

func TestPersonEmailSharedButNone(t *testing.T) {
	person := map[string]any{"id": 7, "name": "Mia", "role": "PARENT", "email": nil}
	newHTTPHub(t, map[string]answer{
		"/api/session?app=survey": {200, sessionBody(person)},
		"/api/apps/survey/people": {200, `[{"id": 7, "name": "Mia", "role": "PARENT", "email": null}]`},
	})
	client := &hub.Client{DefaultAppKey: "survey"}
	found, err := client.FetchSession(home("tok"))
	if err != nil || !found.Person.EmailShared || found.Person.Email != "" {
		t.Fatalf("session %+v, %v", found.Person, err)
	}
	people, err := client.FetchPeople(home("tok"))
	if err != nil || len(people) != 1 || !people[0].EmailShared || people[0].Email != "" {
		t.Fatalf("people %+v, %v", people, err)
	}
}

func TestPersonEmailNotShared(t *testing.T) {
	person := map[string]any{"id": 7, "name": "Mia", "role": "PARENT"}
	newHTTPHub(t, map[string]answer{
		"/api/session?app=survey": {200, sessionBody(person)},
		"/api/apps/survey/people": {200, `[{"id": 7, "name": "Mia", "role": "PARENT"}]`},
	})
	client := &hub.Client{DefaultAppKey: "survey"}
	found, err := client.FetchSession(home("tok"))
	if err != nil || found.Person.EmailShared || found.Person.Email != "" {
		t.Fatalf("session %+v, %v", found.Person, err)
	}
	people, err := client.FetchPeople(home("tok"))
	if err != nil || len(people) != 1 || people[0].EmailShared || people[0].Email != "" {
		t.Fatalf("people %+v, %v", people, err)
	}
}
