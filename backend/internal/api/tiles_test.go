package api_test

import (
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/frankandreas/family-hub/backend/internal/apierr"
	"github.com/frankandreas/family-hub/backend/internal/apitest"
	"github.com/frankandreas/family-hub/backend/internal/family"
)

// The start page's tiles: at home every app with its home address, outside only those with an outside address; what
// parents set on a tile; and when each person last used an app, and what that locks. Invented people. A comment above a
// test names the review it came from, if any.

type fields = map[string]any

// budget is the Budget app, at home only, with these fields changed.
func budget(changes fields) fields {
	return with(fields{"name": "Budget", "icon": "💰", "local_url": "https://budget.local.example.ch", "remote_url": nil}, changes)
}

func meals(changes fields) fields {
	return with(fields{"name": "Essen", "icon": "🍲", "local_url": "https://essen.local.example.ch",
		"remote_url": "https://essen.example.ch"}, changes)
}

func with(tile, changes fields) fields {
	for name, value := range changes {
		tile[name] = value
	}
	return tile
}

type tileAnswer struct {
	ID         int64
	Name       string
	LocalURL   string  `json:"local_url"`
	RemoteURL  *string `json:"remote_url"`
	AppKey     *string `json:"app_key"`
	People     []int64
	ShareEmail bool    `json:"share_email"`
	CFAudience *string `json:"cf_audience"`
	Usage      []struct {
		PersonID int64  `json:"person_id"`
		First    string `json:"first_used_at"`
		Last     string `json:"last_used_at"`
	}
	Locked []int64 `json:"locked_people"`
}

// tileIn is the tile in an answer that has this status.
func tileIn(t *testing.T, got *apitest.Response, status int) (tile tileAnswer) {
	t.Helper()
	if got.Want(status, ""); got.Status == status {
		got.Decode(&tile)
	}
	return tile
}

func addTile(t *testing.T, d *apitest.Device, tile fields) tileAnswer {
	t.Helper()
	return tileIn(t, d.Call("POST", "/api/tiles", tile), 201)
}

// changeTile is the tile after this change, which must succeed.
func changeTile(t *testing.T, d *apitest.Device, id int64, change fields) tileAnswer {
	t.Helper()
	return tileIn(t, patchTile(d, id, change), 200)
}

func patchTile(d *apitest.Device, id int64, change fields) *apitest.Response {
	return d.Call("PATCH", fmt.Sprintf("/api/tiles/%d", id), change)
}

func deleteTile(d *apitest.Device, id int64) *apitest.Response {
	return d.Call("DELETE", fmt.Sprintf("/api/tiles/%d", id), nil)
}

// managed are all tiles as the settings page gets them.
func managed(t *testing.T, d *apitest.Device) (tiles []tileAnswer) {
	t.Helper()
	got := d.Get("/api/tiles/manage")
	got.Want(200, "")
	got.Decode(&tiles)
	return tiles
}

// shown are the names on the start page.
func shown(t *testing.T, d *apitest.Device, headers ...apitest.Headers) []string {
	t.Helper()
	var tiles []struct{ Name string }
	d.Get("/api/tiles", headers...).Decode(&tiles)
	names := []string{}
	for _, tile := range tiles {
		names = append(names, tile.Name)
	}
	return names
}

func TestHomeShowsAllWithHomeAddresses(t *testing.T) {
	w := apitest.New(t, nil)
	w.Get("/api/tiles").Want(401, "not_logged_in")
	w.Login(apitest.Admin)
	if got := w.Get("/api/tiles"); string(got.Body) != "[]\n" {
		t.Errorf("without tiles: %s", got.Body)
	}
	addTile(t, w.Browser(), budget(nil))
	addTile(t, w.Browser(), meals(nil))
	want := `[{"id":1,"name":"Budget","icon":"💰","url":"https://budget.local.example.ch","home_only":true},` +
		`{"id":2,"name":"Essen","icon":"🍲","url":"https://essen.local.example.ch","home_only":false}]` + "\n"
	if got := w.Get("/api/tiles"); got.Status != 200 || string(got.Body) != want {
		t.Errorf("%d %s, want %s", got.Status, got.Body, want)
	}
}

func TestOutsideShowsOnlyOutsideTiles(t *testing.T) {
	w := apitest.New(t, apitest.Access)
	w.AddPerson(apitest.Person{Name: "Mama", Parent: true, Email: "mama@example.ch"})
	w.Login(apitest.Admin)
	addTile(t, w.Browser(), budget(nil))
	addTile(t, w.Browser(), meals(nil))
	// The home-only app and every home address stay unknown outside
	want := `[{"id":2,"name":"Essen","icon":"🍲","url":"https://essen.example.ch","home_only":false}]` + "\n"
	got := w.Device().Get("/api/tiles", apitest.Outside(w.CloudflareToken("mama@example.ch")))
	if got.Status != 200 || string(got.Body) != want {
		t.Errorf("%d %s, want %s", got.Status, got.Body, want)
	}
}

func TestParentsManageTiles(t *testing.T) {
	w := apitest.New(t, nil)
	w.Login(apitest.Admin)
	first, second := addTile(t, w.Browser(), budget(nil)), addTile(t, w.Browser(), meals(nil))
	changed := changeTile(t, w.Browser(), first.ID, fields{"remote_url": "https://budget.example.ch"})
	if changed.RemoteURL == nil || *changed.RemoteURL != "https://budget.example.ch" {
		t.Errorf("outside at %v", changed.RemoteURL)
	}
	w.Call("PUT", "/api/tiles/order", []int64{second.ID, first.ID}).Want(200, "")
	if got := shown(t, w.Browser()); !slices.Equal(got, []string{"Essen", "Budget"}) {
		t.Errorf("shown %q", got)
	}
	if got := managed(t, w.Browser())[0].LocalURL; got != "https://essen.local.example.ch" {
		t.Errorf("first at %q", got)
	}
	if got := deleteTile(w.Browser(), first.ID); got.Status != 200 || string(got.Body) != "{\"deleted\":1}\n" {
		t.Errorf("%d %s", got.Status, got.Body)
	}
	if got := shown(t, w.Browser()); !slices.Equal(got, []string{"Essen"}) {
		t.Errorf("shown %q", got)
	}
	// A new one comes last, whatever was deleted
	addTile(t, w.Browser(), budget(nil))
	if got := shown(t, w.Browser()); !slices.Equal(got, []string{"Essen", "Budget"}) {
		t.Errorf("shown %q", got)
	}
	w.AddPerson(apitest.Person{Name: "Lena"})
	lena := w.Device()
	lena.Login("Lena")
	lena.Call("POST", "/api/tiles", budget(nil)).Want(403, "parents_only")
	lena.Get("/api/tiles/manage").Want(403, "parents_only")
	patchTile(w.Browser(), 99, fields{"name": "X"}).Want(404, "tile_not_found")
	deleteTile(w.Browser(), 99).Want(404, "tile_not_found")
}

func TestAddressesMustBeHTTPS(t *testing.T) {
	w := apitest.New(t, nil)
	w.Login(apitest.Admin)
	tile := addTile(t, w.Browser(), budget(nil))
	for _, c := range []struct {
		status int
		urls   []string
	}{
		{422, []string{
			"http://budget.local.example.ch", "javascript:alert(1)", "budget.local.example.ch", "", "https://",
			"https:///x", "https://a b", "https://a/b c", "https://a b", "https://a/ ", "https://a\u0085", "https://a\v",
			"https://a\n", "\nhttps://a", "http://localhost.evil.example", "http://localhost:/", "http://127.0.0.2",
			"HTTPS://a", "https://a/" + strings.Repeat("x", 291),
		}},
		{200, []string{
			// A development address on this machine
			"http://localhost:5173", "http://127.0.0.1", "http://localhost/x",
			"https://budget.local.example.ch:8443/sub?x=1#y", "https://a/" + strings.Repeat("ü", 290),
		}},
	} {
		for _, url := range c.urls {
			for _, field := range []string{"local_url", "remote_url"} {
				patchTile(w.Browser(), tile.ID, fields{field: url}).Want(c.status, "")
				added := map[int]int{422: 422, 200: 201}[c.status]
				if got := w.Call("POST", "/api/tiles", budget(fields{field: url})); got.Status != added {
					t.Errorf("a new tile with %s %q: %d %s", field, url, got.Status, got.Body)
				}
			}
		}
	}
}

// An app that uses the family login has a key; its people are the ones who may use it (spec 2026-10-30, part A)
func TestTileKeepsKeyAndPeople(t *testing.T) {
	w := apitest.New(t, nil)
	w.Login(apitest.Admin)
	lena := w.AddPerson(apitest.Person{Name: "Lena"})
	tile := addTile(t, w.Browser(), budget(fields{"app_key": "budget", "people": []int64{lena.ID}}))
	if got := managed(t, w.Browser())[0]; *got.AppKey != "budget" || !slices.Equal(got.People, []int64{lena.ID}) {
		t.Errorf("%+v", got)
	}
	if got := changeTile(t, w.Browser(), tile.ID, fields{"people": []int64{}}); len(got.People) != 0 {
		t.Errorf("people %v", got.People)
	}
	if got := changeTile(t, w.Browser(), tile.ID, fields{"app_key": nil}); got.AppKey != nil {
		t.Errorf("key %q", *got.AppKey)
	}
}

func TestAppKeyUnique(t *testing.T) {
	w := apitest.New(t, nil)
	w.Login(apitest.Admin)
	addTile(t, w.Browser(), budget(fields{"app_key": "budget"}))
	w.Call("POST", "/api/tiles", meals(fields{"app_key": "budget"})).Want(409, "app_key_taken")
	if got := managed(t, w.Browser()); len(got) != 1 {
		t.Errorf("%d tiles", len(got))
	}
	second := addTile(t, w.Browser(), meals(nil))
	patchTile(w.Browser(), second.ID, fields{"app_key": "budget"}).Want(409, "app_key_taken")
}

func TestAppKeyFormat(t *testing.T) {
	w := apitest.New(t, nil)
	w.Login(apitest.Admin)
	tile := addTile(t, w.Browser(), budget(nil))
	for _, bad := range []string{"Budget", "b", "budget app", "1budget", "", "budget\n", strings.Repeat("b", 21)} {
		w.Call("POST", "/api/tiles", budget(fields{"app_key": bad})).Want(422, "")
		patchTile(w.Browser(), tile.ID, fields{"app_key": bad}).Want(422, "")
	}
	addTile(t, w.Browser(), budget(fields{"app_key": "b-" + strings.Repeat("2", 18)}))
}

func TestAccessUnknownPerson(t *testing.T) {
	w := apitest.New(t, nil)
	w.Login(apitest.Admin)
	w.Call("POST", "/api/tiles", budget(fields{"app_key": "budget", "people": []int64{9999}})).Want(400, "person_not_found")
	if got := managed(t, w.Browser()); len(got) != 0 {
		t.Errorf("added %+v all the same", got)
	}
	// Nor is anything else of the change stored
	tile := addTile(t, w.Browser(), budget(fields{"app_key": "budget", "people": []int64{1}}))
	patchTile(w.Browser(), tile.ID, fields{"name": "X", "people": []int64{9999}}).Want(400, "person_not_found")
	if got := managed(t, w.Browser())[0]; !reflect.DeepEqual(got, tile) {
		t.Errorf("%+v, want %+v", got, tile)
	}
}

func TestStartPageShowsOwnApps(t *testing.T) {
	w := apitest.New(t, nil)
	w.Login(apitest.Admin)
	w.AddPerson(apitest.Person{Name: "Lena"})
	addTile(t, w.Browser(), budget(fields{"app_key": "budget", "people": []int64{1}}))
	addTile(t, w.Browser(), meals(nil))
	if got := shown(t, w.Browser()); !slices.Equal(got, []string{"Budget", "Essen"}) {
		t.Errorf("shown %q", got)
	}
	// A keyed app only for the people on its list; a plain link for everyone
	lena := w.Device()
	lena.Login("Lena")
	if got := shown(t, lena); !slices.Equal(got, []string{"Essen"}) {
		t.Errorf("shown %q to Lena", got)
	}
}

func TestParentsSwitchEmailSharingOnATile(t *testing.T) {
	w := apitest.New(t, nil)
	w.Login(apitest.Admin)
	tile := addTile(t, w.Browser(), fields{"name": "Bewerbungen", "local_url": "https://job.local.example.ch", "app_key": "jobs"})
	if tile.ShareEmail {
		t.Error("shares addresses from the start")
	}
	if !changeTile(t, w.Browser(), tile.ID, fields{"share_email": true}).ShareEmail {
		t.Error("not switched on")
	}
}

// hub#12: a tile may name its app's Cloudflare Access application (its AUD tag). Then a Cloudflare login counts for that
// app only when Cloudflare made it for that application: one leaked from another family app, or the hub, gets nowhere
var mealsAudience = strings.Repeat("a", 64)

func TestParentsSetATilesCloudflareApplication(t *testing.T) {
	w := apitest.New(t, nil)
	w.Login(apitest.Admin)
	tile := addTile(t, w.Browser(), fields{"name": "Essen", "local_url": "https://essen.local.example.ch", "app_key": "meals"})
	if tile.CFAudience != nil {
		t.Errorf("audience %q", *tile.CFAudience)
	}
	if got := changeTile(t, w.Browser(), tile.ID, fields{"cf_audience": mealsAudience}); *got.CFAudience != mealsAudience {
		t.Errorf("audience %q", *got.CFAudience)
	}
	// Cloudflare's tags are 64 hex characters; anything else is a typo
	patchTile(w.Browser(), tile.ID, fields{"cf_audience": "essen"}).Want(422, "")
	if got := changeTile(t, w.Browser(), tile.ID, fields{"cf_audience": nil}); got.CFAudience != nil {
		t.Errorf("audience %q", *got.CFAudience)
	}
}

// Security review 2026-10-30, finding 1: through the tiles one parent could cut the other off an app or replace it

// sharedTile is a hub where Admin (logged in) and the parent Mia may use Budget.
func sharedTile(t *testing.T) (w *apitest.World, mia, tile int64) {
	t.Helper()
	w = apitest.New(t, nil)
	w.Login(apitest.Admin)
	mia = w.AddPerson(apitest.Person{Name: "Mia", Parent: true}).ID
	return w, mia, addTile(t, w.Browser(), budget(fields{"app_key": "budget", "people": []int64{1, mia}})).ID
}

// uses opens Budget as this person: it asks the hub with their login.
func uses(t *testing.T, w *apitest.World, name string) *apitest.Device {
	t.Helper()
	d := w.Device()
	d.Login(name)
	if got := d.Get("/api/session?app=budget").JSON(); got["access"] != true {
		t.Fatalf("%s: %v", name, got)
	}
	return d
}

func TestAParentCantTakeAnAppFromAnother(t *testing.T) {
	w, mia, tile := sharedTile(t)
	lena := w.AddPerson(apitest.Person{Name: "Lena"}).ID
	uses(t, w, "Mia")
	patchTile(w.Browser(), tile, fields{"people": []int64{1}}).Want(403, "tile_other_parent")
	patchTile(w.Browser(), tile, fields{"app_key": "other"}).Want(403, "tile_key_in_use")
	patchTile(w.Browser(), tile, fields{"app_key": nil}).Want(403, "tile_key_in_use")
	deleteTile(w.Browser(), tile).Want(403, "tile_other_parent")
	// Children and oneself: as before
	changeTile(t, w.Browser(), tile, fields{"people": []int64{1, mia, lena}})
	changeTile(t, w.Browser(), tile, fields{"people": []int64{mia}})
}

// Who is locked is decided on what is stored at the change, not when the request came.
func TestAnAppUsedMeanwhileIsLocked(t *testing.T) {
	for body, code := range map[string]string{
		`{"people": [1]}`: "tile_other_parent", `{"app_key": "other"}`: "tile_key_in_use",
	} {
		w, mia, tile := sharedTile(t)
		callMeanwhile(w.Browser(), "PATCH", fmt.Sprintf("/api/tiles/%d", tile), body, func() {
			if err := family.NoteUse(t.Context(), w.DB, tile, mia, w.Now()); err != nil {
				t.Error(err)
			}
		}).Want(403, code)
	}
}

// Deleting has no body to wait in: the parent who asks is read again there, too.
func TestAParentWhoIsNoneAnyMoreDeletesNoTile(t *testing.T) {
	w, _, tile := sharedTile(t)
	admin := w.Person(apitest.Admin)
	w.Exec("UPDATE people SET role = 'CHILD' WHERE id = 1")
	err := family.NewTiles(w.DB).Delete(t.Context(), admin, tile)
	if e, ok := err.(*apierr.Error); !ok || e.Status != 403 || e.Detail != "parents_only" {
		t.Errorf("%v", err)
	}
}

func TestAParentWhoNeverUsedTheAppCanBeRemoved(t *testing.T) {
	// Unticking someone who never opened the app, deleting it or correcting its key takes nothing from them
	w, mia, tile := sharedTile(t)
	w.Get("/api/session?app=budget").Want(200, "") // only the admin uses it
	if got := changeTile(t, w.Browser(), tile, fields{"app_key": "planner"}); *got.AppKey != "planner" {
		t.Errorf("key %q", *got.AppKey)
	}
	changeTile(t, w.Browser(), tile, fields{"people": []int64{1}})
	other := addTile(t, w.Browser(), budget(fields{"app_key": "budget", "people": []int64{1, mia}}))
	deleteTile(w.Browser(), other.ID).Want(200, "")
}

func TestLastUsedPerPerson(t *testing.T) {
	w, mia, _ := sharedTile(t)
	if got := managed(t, w.Browser())[0].Usage; got == nil || len(got) != 0 {
		t.Errorf("used before: %v", got)
	}
	uses(t, w, "Mia")
	usage := managed(t, w.Browser())[0].Usage
	if len(usage) != 1 || usage[0].PersonID != mia || !strings.HasSuffix(usage[0].Last, "Z") || usage[0].First != usage[0].Last {
		t.Errorf("%+v", usage)
	}
}

func TestLastUsedIsRefreshedAtMostHourly(t *testing.T) {
	w := apitest.New(t, nil)
	start := time.Date(2026, 11, 6, 8, 0, 0, 0, time.UTC)
	w.SetNow(start)
	w.Login(apitest.Admin)
	addTile(t, w.Browser(), budget(fields{"app_key": "budget", "people": []int64{1}}))
	for _, c := range []struct {
		after      time.Duration
		path, last string
	}{
		{0, "/api/session?app=budget", "2026-11-06T08:00:00Z"},
		{30 * time.Minute, "/api/session?app=budget", "2026-11-06T08:00:00Z"},
		{time.Hour - time.Second, "/api/apps/budget/forward-auth", "2026-11-06T08:00:00Z"},
		{90 * time.Minute, "/api/apps/budget/people", "2026-11-06T09:30:00Z"},
		{150 * time.Minute, "/api/apps/budget/forward-auth", "2026-11-06T10:30:00Z"},
	} {
		w.SetNow(start.Add(c.after))
		w.Get(c.path).Want(200, "")
		usage := managed(t, w.Browser())[0].Usage
		if len(usage) != 1 || usage[0].First != "2026-11-06T08:00:00Z" || usage[0].Last != c.last {
			t.Errorf("after %s: %+v, want %s", c.after, usage, c.last)
		}
	}
}

func TestOnlyLoginsWithAccessCount(t *testing.T) {
	w := apitest.New(t, nil)
	w.Login(apitest.Admin)
	w.AddPerson(apitest.Person{Name: "Mia", Parent: true})
	addTile(t, w.Browser(), budget(fields{"app_key": "budget"}))
	mia := w.Device()
	mia.Get("/api/session?app=budget").Want(200, "")
	mia.Login("Mia")
	if got := mia.Get("/api/session?app=budget").JSON(); got["access"] != false {
		t.Errorf("%v", got)
	}
	if got := managed(t, w.Browser())[0]; len(got.Usage) != 0 || len(got.People) != 0 {
		t.Errorf("%+v", got)
	}
}

func TestNewKeyOrUntickForgetsTheUse(t *testing.T) {
	w, mia, tile := sharedTile(t)
	w.Get("/api/session?app=budget").Want(200, "")
	if got := changeTile(t, w.Browser(), tile, fields{"app_key": "money"}).Usage; len(got) != 0 {
		t.Errorf("after the new key: %v", got)
	}
	w.Get("/api/session?app=money").Want(200, "")
	if got := managed(t, w.Browser())[0].Usage; len(got) != 1 {
		t.Errorf("under the new key: %v", got)
	}
	changeTile(t, w.Browser(), tile, fields{"people": []int64{mia}})
	if got := changeTile(t, w.Browser(), tile, fields{"people": []int64{1, mia}}).Usage; len(got) != 0 {
		t.Errorf("after the untick: %v", got)
	}
}

// The settings page shows the rules without knowing them (#25): the backend says what the parent asking can't change
func TestTheAnswerSaysWhatIsLocked(t *testing.T) {
	w, mia, tile := sharedTile(t)
	kid := w.AddPerson(apitest.Person{Name: "Kid"}).ID
	if got := managed(t, w.Browser())[0].Locked; got == nil || len(got) != 0 {
		t.Errorf("locked before: %v", got)
	}
	miasDevice := uses(t, w, "Mia")
	if got := managed(t, w.Browser())[0].Locked; !slices.Equal(got, []int64{mia}) {
		t.Errorf("locked %v", got)
	}
	if got := changeTile(t, w.Browser(), tile, fields{"name": "Geld"}).Locked; !slices.Equal(got, []int64{mia}) {
		t.Errorf("locked after a change %v", got)
	}
	// Mia herself may untick herself: nothing is locked for her
	if got := managed(t, miasDevice)[0].Locked; len(got) != 0 {
		t.Errorf("locked for Mia %v", got)
	}
	var people []struct {
		ID      int64
		CanEdit bool `json:"can_edit"`
	}
	w.Get("/api/people").Decode(&people)
	for _, p := range people {
		if want := map[int64]bool{1: true, kid: true, mia: false}[p.ID]; p.CanEdit != want {
			t.Errorf("person %d can be changed: %v", p.ID, p.CanEdit)
		}
	}
}
