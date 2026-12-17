package api_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/frankandreas/family-hub/backend/internal/api"
	"github.com/frankandreas/family-hub/backend/internal/apitest"
	"github.com/frankandreas/family-hub/backend/internal/auth"
	"github.com/frankandreas/family-hub/backend/internal/config"
	"github.com/frankandreas/family-hub/backend/internal/db/q"
	"github.com/frankandreas/family-hub/backend/internal/family"
	"github.com/frankandreas/family-hub/backend/internal/pins"
)

// Parents manage the family's people in one place: names, e-mail addresses, PINs, roles; each parent only themselves
// and the children. Invented people. A comment above a test names the review it came from, if any.

// listed are the names in the parents' list, with whether the one asking may change them.
func listed(t *testing.T, d *apitest.Device) (names []string, editable []bool) {
	t.Helper()
	got := d.Get("/api/people")
	if got.Want(200, ""); got.Status != 200 {
		return nil, nil
	}
	var people []struct {
		Name    string
		CanEdit bool `json:"can_edit"`
	}
	got.Decode(&people)
	for _, p := range people {
		names, editable = append(names, p.Name), append(editable, p.CanEdit)
	}
	return names, editable
}

func TestParentsAddAndList(t *testing.T) {
	w := apitest.New(t, nil)
	w.Login(apitest.Admin)
	got := w.Call("POST", "/api/people", map[string]any{
		"name": " Lena ", "pin": "5678", "role": "CHILD", "email": "Lena@Example.ch", "color": "#f59e0b",
	})
	// The address counts once confirmed (security review 2026-10-30); until then it waits
	want := map[string]any{
		"id": 2.0, "name": "Lena", "email": nil, "email_pending": "lena@example.ch", "role": "CHILD", "active": true,
		"color": "#f59e0b", "language": "de", "language_chosen": false, "theme": "aurora", "at_home": true, "can_edit": true,
	}
	if got.Status != 201 || !reflect.DeepEqual(got.JSON(), want) {
		t.Errorf("%d %s\nwant %v", got.Status, got.Body, want)
	}
	add(t, w.Browser(), "ben", nil)
	add(t, w.Browser(), "Mia", map[string]any{"role": "PARENT"})
	names, editable := listed(t, w.Browser())
	if !slices.Equal(names, []string{"Admin", "ben", "Lena", "Mia"}) ||
		!slices.Equal(editable, []bool{true, true, true, false}) {
		t.Errorf("%q %v", names, editable)
	}
	// Lena can log in with her PIN, but can't manage people
	w.Call("POST", "/api/logout", nil)
	w.Login("Lena")
	w.Get("/api/people").Want(403, "parents_only")
	w.Call("POST", "/api/people", map[string]any{"name": "Tim", "pin": "1111", "role": "CHILD"}).Want(403, "parents_only")
}

func TestUniqueNamesAndEmails(t *testing.T) {
	w := apitest.New(t, nil)
	w.Login(apitest.Admin)
	w.AddPerson(apitest.Person{Name: "Lena", Email: "lena@example.ch"})
	w.AddPerson(apitest.Person{Name: "Ben"})
	w.Call("POST", "/api/people", map[string]any{"name": " lena ", "pin": "1111", "role": "CHILD"}).Want(409, "name_taken")
	w.Call("POST", "/api/people", map[string]any{"name": "Tim", "pin": "1111", "email": "LENA@example.ch"}).
		Want(409, "email_taken")
	w.Call("PATCH", "/api/people/3", map[string]any{"name": "LENA"}).Want(409, "name_taken")
	w.Call("PATCH", "/api/people/3", map[string]any{"name": "Tim", "email": "Lena@example.ch"}).Want(409, "email_taken")
	if w.Person("Ben").Name != "Ben" {
		t.Error("half of a refused change is stored")
	}
	// One's own name and address aren't taken
	w.Call("PATCH", "/api/people/2", map[string]any{"name": "LENA", "email": "lena@example.ch"}).Want(200, "")
	for _, bad := range []map[string]any{{"pin": "12"}, {"email": "no-at-sign"}, {"color": "red"}, {"name": ""},
		{"name": strings.Repeat("a", 51)}, {"role": "ADMIN"}, {"language": "fr"}, {"color": "#12345g"}} {
		body := map[string]any{"name": "Tim", "pin": "1111", "role": "CHILD"}
		for name, value := range bad {
			body[name] = value
		}
		w.Call("POST", "/api/people", body).Want(422, "")
		if bad["pin"] == nil {
			w.Call("PATCH", "/api/people/3", bad).Want(422, "")
		}
	}
}

func TestEditAndDeactivate(t *testing.T) {
	w := apitest.New(t, nil)
	w.Login(apitest.Admin)
	add(t, w.Browser(), "Lena", nil)
	lena := w.Device()
	lena.Login("Lena")
	changed := w.Call("PATCH", "/api/people/2", map[string]any{"name": "Lena M.", "email": "lena@example.ch"}).JSON()
	if changed["name"] != "Lena M." || changed["email_pending"] != "lena@example.ch" {
		t.Errorf("%v", changed)
	}
	w.Call("PATCH", "/api/people/2", map[string]any{"email": nil}).Want(200, "")
	wantEmails(t, w, "Lena M.", "", "")
	lena.Get("/api/me").Want(200, "")
	if got := w.Call("PATCH", "/api/people/2", map[string]any{"active": false}).JSON()["active"]; got != false {
		t.Errorf("active %v", got)
	}
	w.Device().TryLogin("Lena M.", apitest.PersonPIN).Want(401, "wrong_name_or_pin")
	// The logins from before stay ended when they come back
	w.Call("PATCH", "/api/people/2", map[string]any{"active": true}).Want(200, "")
	lena.Get("/api/me").Want(401, "not_logged_in")
	w.Call("PATCH", "/api/people/99", map[string]any{"active": true}).Want(404, "person_not_found")
	w.Call("PATCH", "/api/people/x", map[string]any{"active": true}).Want(422, "")
}

func TestLastParentIsKept(t *testing.T) {
	w := apitest.New(t, nil)
	w.Login(apitest.Admin)
	w.AddPerson(apitest.Person{Name: "Papa", Parent: true, Inactive: true})
	pin := apitest.AdminPIN
	for _, change := range []map[string]any{
		{"role": "CHILD", "current_pin": pin}, {"active": false, "current_pin": pin},
		{"role": "CHILD", "active": false, "current_pin": pin},
	} {
		w.Call("PATCH", "/api/people/1", change).Want(400, "last_parent")
	}
	// With a second parent it's allowed
	add(t, w.Browser(), "Mama", map[string]any{"role": "PARENT"})
	w.Call("PATCH", "/api/people/1", map[string]any{"active": false, "current_pin": pin}).Want(200, "")
}

func TestPINs(t *testing.T) {
	w := apitest.New(t, nil)
	w.Login(apitest.Admin)
	add(t, w.Browser(), "Lena", nil)
	before := w.Device()
	before.Login("Lena")
	for range 5 {
		w.Device().TryLogin("Lena", "0000")
	}
	// A parent sets anyone's PIN; it ends that person's logins and lifts a lock
	if got := w.Call("PUT", "/api/people/2/pin", map[string]any{"pin": "2468"}); got.Status != 200 || got.JSON()["ok"] != true {
		t.Errorf("%d %s", got.Status, got.Body)
	}
	before.Get("/api/me").Want(401, "not_logged_in")
	w.Call("POST", "/api/logout", nil)
	w.Login("Lena", "2468")
	// Everyone changes their own with the old one
	w.Call("PUT", "/api/me/pin", map[string]any{"old_pin": "0000", "pin": "1357"}).Want(401, "wrong_pin")
	w.Call("PUT", "/api/me/pin", map[string]any{"old_pin": "2468", "pin": "1357"}).Want(200, "")
	// Changing the own PIN keeps this device logged in
	w.Get("/api/me").Want(200, "")
	w.Call("POST", "/api/logout", nil)
	w.Login("Lena", "1357")
}

func TestOwnLanguageAndColour(t *testing.T) {
	w := apitest.New(t, nil)
	w.Login(apitest.Admin)
	me := w.Call("PATCH", "/api/me", map[string]any{"language": "en", "color": "#10b981"}).JSON()
	if me["language"] != "en" || me["language_chosen"] != true || me["color"] != "#10b981" {
		t.Errorf("%v", me)
	}
	w.Call("PATCH", "/api/me", map[string]any{"language": "fr"}).Want(422, "")
	w.Call("PATCH", "/api/me", map[string]any{"color": "red"}).Want(422, "")
}

func TestOwnTheme(t *testing.T) {
	w := apitest.New(t, nil)
	w.Login(apitest.Admin)
	for _, theme := range []string{"aurora", "light", "pastel"} {
		if me := w.Call("PATCH", "/api/me", map[string]any{"theme": theme}); me.Status != 200 || me.JSON()["theme"] != theme {
			t.Errorf("%s: %d %s", theme, me.Status, me.Body)
		}
	}
	w.Call("PATCH", "/api/me", map[string]any{"theme": "daely"}).Want(422, "")
}

// Each parent changes only themselves and the children (hub hardening, spec 2026-10-30, part 2)

func TestParentCantChangeAnotherParent(t *testing.T) {
	w := apitest.New(t, nil)
	w.Login(apitest.Admin)
	add(t, w.Browser(), "Mia", map[string]any{"role": "PARENT"})
	before := w.Person("Mia")
	w.Call("PATCH", "/api/people/2", map[string]any{"color": "#000000"}).Want(403, "other_parent")
	w.Call("PUT", "/api/people/2/pin", map[string]any{"pin": "9999"}).Want(403, "other_parent")
	w.Call("PATCH", "/api/people/2", map[string]any{"active": false}).Want(403, "other_parent")
	w.Call("PATCH", "/api/people/2", map[string]any{"email": "a@example.org", "current_pin": "1234"}).Want(403, "other_parent")
	if now := w.Person("Mia"); !reflect.DeepEqual(now, before) {
		t.Errorf("%+v, before %+v", now, before)
	}
}

func TestParentStillManagesChildren(t *testing.T) {
	w := apitest.New(t, nil)
	w.Login(apitest.Admin)
	add(t, w.Browser(), "Lena", nil)
	w.Call("PATCH", "/api/people/2", map[string]any{"name": "Lea"}).Want(200, "")
	w.Call("PUT", "/api/people/2/pin", map[string]any{"pin": "2468"}).Want(200, "")
}

func TestParentChangesThemselves(t *testing.T) {
	w := apitest.New(t, nil)
	w.Login(apitest.Admin)
	w.Call("PATCH", "/api/people/1", map[string]any{"color": "#123456"}).Want(200, "")
}

// A browser left logged in must not be enough for a parent to give up their own parent role: it takes their PIN, checked
// as at the login (hub hardening 2026-12-17, point 1)
func TestGivingUpOwnParentRoleNeedsPIN(t *testing.T) {
	w := apitest.New(t, nil)
	w.Login(apitest.Admin)
	add(t, w.Browser(), "Mia", map[string]any{"role": "PARENT"})
	add(t, w.Browser(), "Lena", nil)
	child := map[string]any{"role": "CHILD"}
	w.Call("PATCH", "/api/people/1", child).Want(400, "pin_needed")
	w.Call("PATCH", "/api/people/1", map[string]any{"role": "CHILD", "current_pin": nil}).Want(400, "pin_needed")
	w.Call("PATCH", "/api/people/1", map[string]any{"role": "CHILD", "current_pin": "0000"}).Want(401, "wrong_pin")
	// It counts like a wrong PIN at the login
	if admin := w.Person(apitest.Admin); admin.FailedLogins != 1 || admin.Role != family.Parent {
		t.Errorf("%d wrong PINs, role %s", admin.FailedLogins, admin.Role)
	}
	// Keeping the role, or changing a child's, needs none
	w.Call("PATCH", "/api/people/1", map[string]any{"role": "PARENT", "color": "#123456"}).Want(200, "")
	w.Call("PATCH", "/api/people/1", map[string]any{"role": nil}).Want(200, "")
	w.Call("PATCH", "/api/people/3", map[string]any{"role": "PARENT"}).Want(200, "")
	got := w.Call("PATCH", "/api/people/1", map[string]any{"role": "CHILD", "current_pin": apitest.AdminPIN})
	if got.Status != 200 || got.JSON()["role"] != "CHILD" {
		t.Errorf("%d %s", got.Status, got.Body)
	}
}

// Deactivating oneself ends every login and only another parent undoes it: it takes the PIN as well (hub hardening
// 2026-12-17)
func TestDeactivatingOneselfNeedsPIN(t *testing.T) {
	w := apitest.New(t, nil)
	w.Login(apitest.Admin)
	add(t, w.Browser(), "Mia", map[string]any{"role": "PARENT"})
	add(t, w.Browser(), "Lena", nil)
	w.Call("PATCH", "/api/people/1", map[string]any{"active": false}).Want(400, "pin_needed")
	w.Call("PATCH", "/api/people/1", map[string]any{"active": false, "current_pin": "0000"}).Want(401, "wrong_pin")
	if admin := w.Person(apitest.Admin); admin.FailedLogins != 1 || !admin.Active {
		t.Errorf("%d wrong PINs, active %v", admin.FailedLogins, admin.Active)
	}
	// Staying active, or deactivating a child, needs none
	w.Call("PATCH", "/api/people/1", map[string]any{"active": true}).Want(200, "")
	w.Call("PATCH", "/api/people/1", map[string]any{"active": nil}).Want(200, "")
	w.Call("PATCH", "/api/people/3", map[string]any{"active": false}).Want(200, "")
	got := w.Call("PATCH", "/api/people/1", map[string]any{"active": false, "current_pin": apitest.AdminPIN})
	if got.Status != 200 || got.JSON()["active"] != false {
		t.Errorf("%d %s", got.Status, got.Body)
	}
}

func TestGivingUpOwnParentRoleIsLockedLikeTheLogin(t *testing.T) {
	w := apitest.New(t, nil)
	w.Login(apitest.Admin)
	add(t, w.Browser(), "Mia", map[string]any{"role": "PARENT"})
	for range pins.MaxFailedLogins {
		w.Call("PATCH", "/api/people/1", map[string]any{"role": "CHILD", "current_pin": "0000"}).Want(401, "wrong_pin")
	}
	locked := w.Call("PATCH", "/api/people/1", map[string]any{"role": "CHILD", "current_pin": apitest.AdminPIN})
	if detail, _ := locked.Detail().(map[string]any); locked.Status != 429 || detail["code"] != "locked" {
		t.Errorf("%d %s", locked.Status, locked.Body)
	}
	if admin := w.Person(apitest.Admin); admin.Role != family.Parent {
		t.Errorf("role %s", admin.Role)
	}
}

// A PIN changed while the old one is checked refuses the change, as it does at the login
func TestGivingUpOwnParentRoleRefusedWhenThePINChangesMeanwhile(t *testing.T) {
	w := apitest.New(t, nil)
	w.AddPerson(apitest.Person{Name: "Mia", Parent: true})
	w.Login(apitest.Admin)
	verify := w.Pins.Verify
	w.Pins.Verify = func(pin, hash string) bool {
		w.Exec("UPDATE people SET pin_hash = 'new' WHERE id = 1")
		return verify(pin, hash)
	}
	w.Call("PATCH", "/api/people/1", map[string]any{"role": "CHILD", "current_pin": apitest.AdminPIN}).Want(401, "wrong_pin")
	if admin := w.Person(apitest.Admin); admin.Role != family.Parent {
		t.Errorf("role %s", admin.Role)
	}
}

func TestOwnPINOnlyWithTheOldOne(t *testing.T) {
	// A browser left logged in must not be enough to set a parent's own PIN: that goes through /me/pin
	w := apitest.New(t, nil)
	w.Login(apitest.Admin)
	w.Call("PUT", "/api/people/1/pin", map[string]any{"pin": "9999"}).Want(403, "own_pin_needs_old_pin")
	w.Call("PUT", "/api/people/99/pin", map[string]any{"pin": "9999"}).Want(404, "person_not_found")
	w.Login(apitest.Admin)
}

func TestLastParentCheckHoldsInParallel(t *testing.T) {
	w := apitest.New(t, nil)
	w.AddPerson(apitest.Person{Name: "Mia", Parent: true})
	for range 10 {
		w.Exec("UPDATE people SET role = 'PARENT'")
		who := make(chan int, 2)
		devices := []*apitest.Device{w.Device(), w.Device()}
		devices[0].Login(apitest.Admin)
		devices[1].Login("Mia")
		who <- 0
		who <- 1
		got := statuses(2, func() *apitest.Response {
			i := <-who
			pin := []string{apitest.AdminPIN, apitest.PersonPIN}[i]
			return devices[i].Call("PATCH", fmt.Sprintf("/api/people/%d", i+1), map[string]any{"role": "CHILD", "current_pin": pin})
		})
		if !slices.Equal(got, []int{200, 400}) {
			t.Errorf("answered %v", got)
		}
	}
}

// Privacy review 2026-11-07: someone who left the family for good can be removed, with everything the hub kept about
// them; their name and address are free again. Only once inactive, and never another parent
func TestDeleteSomeoneWhoLeft(t *testing.T) {
	w := apitest.New(t, apitest.MailsOn)
	lena := w.AddPerson(apitest.Person{Name: "Lena", Email: "lena@example.ch"})
	tile := w.AddTile(apitest.Tile{Key: "budget"}, lena, w.Person(apitest.Admin))
	w.Device().Login("Lena")
	ask(w.Device(), "Lena").Want(200, "")
	w.Login(apitest.Admin)
	w.Call("PATCH", "/api/people/2", map[string]any{"email": "new@example.ch"}).Want(200, "")
	count := func(table string) (n int) {
		t.Helper()
		if err := w.DB.QueryRow("SELECT count(*) FROM "+table+" WHERE person_id = ?", lena.ID).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	tables := []string{"known_devices", "pin_resets", "email_confirms", "tile_access"}
	for _, table := range tables {
		if count(table) == 0 {
			t.Errorf("nothing in %s to begin with", table)
		}
	}

	w.Call("DELETE", "/api/people/2", nil).Want(409, "person_active")
	w.Call("PATCH", "/api/people/2", map[string]any{"active": false}).Want(200, "")
	got := w.Call("DELETE", "/api/people/2", nil)
	if got.Status != 200 || !reflect.DeepEqual(got.JSON(), map[string]any{"deleted": 2.0}) {
		t.Errorf("%d %s", got.Status, got.Body)
	}
	for _, table := range tables {
		if n := count(table); n != 0 {
			t.Errorf("%d rows left in %s", n, table)
		}
	}
	var others int
	if err := w.DB.QueryRow("SELECT count(*) FROM tile_access WHERE tile_id = ?", tile).Scan(&others); err != nil || others != 1 {
		t.Errorf("the app is for %d people (%v), want the Admin", others, err)
	}
	if names, _ := listed(t, w.Browser()); !slices.Equal(names, []string{"Admin"}) {
		t.Errorf("%q", names)
	}
	// A new Lena is someone else to the apps: a deleted person's id never comes back (AUTOINCREMENT)
	if id := add(t, w.Browser(), "Lena", email("lena@example.ch")); id <= lena.ID {
		t.Errorf("id %d again", id)
	}
	w.Call("DELETE", "/api/people/2", nil).Want(404, "person_not_found")
}

func TestDeleteOnlyWhoOneMayChange(t *testing.T) {
	w := apitest.New(t, nil)
	w.Login(apitest.Admin)
	add(t, w.Browser(), "Mia", map[string]any{"role": "PARENT"})
	w.Call("DELETE", "/api/people/2", nil).Want(403, "other_parent")
	w.Exec("UPDATE people SET active = 0 WHERE id = 2")
	w.Call("DELETE", "/api/people/2", nil).Want(403, "other_parent")
	w.Exec("UPDATE people SET active = 1 WHERE id = 2")
	add(t, w.Browser(), "Tim", nil)
	w.Call("PATCH", "/api/people/3", map[string]any{"active": false}).Want(200, "")
	w.Call("POST", "/api/logout", nil)
	w.Login("Mia")
	// Mia manages the children too; a child manages no one
	add(t, w.Browser(), "Ben", nil)
	w.Call("POST", "/api/logout", nil)
	w.Login("Ben")
	w.Call("DELETE", "/api/people/3", nil).Want(403, "parents_only")
}

func TestThemesMatchThePackage(t *testing.T) {
	// The hub accepts exactly the themes the package knows (light themes design 2026-11-29)
	index, err := os.ReadFile("../../../theme/index.js")
	if err != nil {
		t.Fatal(err)
	}
	list := regexp.MustCompile(`THEMES = Object\.freeze\(\[([^\]]*)\]\)`).FindSubmatch(index)
	if list == nil {
		t.Fatal("no THEMES in theme/index.js")
	}
	var themes []string
	for _, name := range regexp.MustCompile(`'([\w-]+)'`).FindAllSubmatch(list[1], -1) {
		themes = append(themes, string(name[1]))
	}
	if !slices.Equal(themes, config.Themes) {
		t.Errorf("the package has %q, the hub %q", themes, config.Themes)
	}
	// And so does what a person may pick
	registry, bodies := api.BodySchemas(apitest.New(t, nil).Handler)
	var accepted []string
	for _, theme := range registry.SchemaFromRef(bodies["PATCH /api/me"].Ref).Properties["theme"].Enum {
		accepted = append(accepted, theme.(string))
	}
	if !slices.Equal(themes, accepted) {
		t.Errorf("the package has %q, PATCH /api/me takes %q", themes, accepted)
	}
}

func TestAChangedLookGivesAFreshSessionCookie(t *testing.T) {
	// The apps keep the hub's answer about a login for a minute, keyed by its token: after a person changes their own
	// theme, language or colour at home, the hub hands out the same login with a new token, so every app asks it anew and
	// shows the change at once (light themes, 2026-11-29)
	w := apitest.New(t, nil)
	w.Login(apitest.Admin)
	for _, change := range []map[string]any{{"theme": "pastel"}, {"language": "en"}, {"language": nil}, {"color": "#123456"}} {
		before := w.Cookie(auth.SessionCookie)
		after := w.Call("PATCH", "/api/me", change).Cookies()[auth.SessionCookie]
		if after == nil || after.Value == before {
			t.Fatalf("%v: no new cookie", change)
		}
		old, renewed := claims(t, w, before, "session"), claims(t, w, after.Value, "session")
		if old.JTI != renewed.JTI || old.Subject != renewed.Subject {
			t.Errorf("%v: %+v became %+v", change, old, renewed)
		}
		// Still the same login: both tokens work, and "Log out" would end them together (same jti)
		w.Get("/api/me").Want(200, "")
		// Nothing changed: no new cookie
		if again := w.Call("PATCH", "/api/me", change); again.Status != 200 || again.Header["Set-Cookie"] != nil {
			t.Errorf("%v again: %d, cookies %q", change, again.Status, again.Header["Set-Cookie"])
		}
	}
	w.Call("PATCH", "/api/me", "{}").Want(200, "")
}

// Managing people, PINs and apps: at home only, and with the manage cookie only the hub gets (spec 2026-10-30 hub
// hardening, part 1)

func TestSessionCookieAloneCantManage(t *testing.T) {
	w := apitest.New(t, nil)
	w.Login(apitest.Admin)
	w.SetCookie(auth.ManageCookie, "")
	w.Get("/api/people").Want(403, "login_again")
	w.Call("PATCH", "/api/me", map[string]any{"color": "#112233"}).Want(403, "login_again")
	w.Get("/api/me").Want(200, "")
	w.Get("/api/tiles").Want(200, "")
}

func TestManageCookieOfAnotherLoginIsRefused(t *testing.T) {
	w := apitest.New(t, nil)
	other := w.Device()
	w.Login(apitest.Admin)
	other.Login(apitest.Admin)
	w.SetCookie(auth.ManageCookie, other.Cookie(auth.ManageCookie))
	w.Get("/api/people").Want(403, "login_again")
	w.Call("PATCH", "/api/me", map[string]any{"color": "#112233"}).Want(403, "login_again")
}

// Second check behind the first ones (tests review 2026-11-07): refuses on its own, should the first one change
func TestManageCookieMustNameTheSamePerson(t *testing.T) {
	w := apitest.New(t, nil)
	lena := w.AddPerson(apitest.Person{Name: "Lena", Parent: true})
	w.Login(apitest.Admin)
	// Lena's manage token, made for the Admin's very login
	jti := claims(t, w, w.Cookie(auth.SessionCookie), "session").JTI
	_, manage, err := auth.NewTokens(w.Key, w.Now).Issue(lena.ID, lena.TokenVersion, jti)
	if err != nil {
		t.Fatal(err)
	}
	w.SetCookie(auth.ManageCookie, manage)
	w.Get("/api/me").Want(200, "")
	w.Call("PATCH", "/api/me", map[string]any{"color": "#123456"}).Want(403, "login_again")
}

// Security review 2026-10-29
func TestManagingOnlyAtHome(t *testing.T) {
	// A parent logged in through Cloudflare (a mailbox someone broke into) can't take over the family's accounts
	w := apitest.New(t, apitest.Access)
	w.AddPerson(apitest.Person{Name: "Mama", Parent: true, Email: "mama@example.ch"})
	outside := apitest.Outside(w.CloudflareToken("mama@example.ch"))
	me := w.Get("/api/me", outside).JSON()
	if me["name"] != "Mama" || me["at_home"] != false {
		t.Errorf("%v", me)
	}
	for _, c := range []struct {
		request string
		body    any
	}{
		{"GET /api/people", nil},
		{"POST /api/people", map[string]any{"name": "Tim", "pin": "1111", "role": "CHILD"}},
		{"PATCH /api/people/2", map[string]any{"email": "evil@example.com"}},
		{"PUT /api/people/2/pin", map[string]any{"pin": "1111"}},
		{"DELETE /api/people/2", nil},
		{"PUT /api/me/pin", map[string]any{"old_pin": "5678", "pin": "1111"}},
		{"GET /api/tiles/manage", nil},
		{"POST /api/tiles", map[string]any{"name": "X", "local_url": "https://x.example.ch"}},
		{"PATCH /api/tiles/1", map[string]any{"name": "X"}},
		{"DELETE /api/tiles/1", nil},
		{"PUT /api/tiles/order", []int{}},
	} {
		method, path, _ := strings.Cut(c.request, " ")
		w.Call(method, path, c.body, outside).Want(403, "manage_at_home_only")
	}
	// Using the apps and one's own settings still works outside; there is no hub login to renew
	w.Get("/api/tiles", outside).Want(200, "")
	got := w.Call("PATCH", "/api/me", map[string]any{"language": "en"}, outside)
	if got.Status != 200 || got.JSON()["language"] != "en" || got.JSON()["at_home"] != false || got.Header["Set-Cookie"] != nil {
		t.Errorf("%d %s, cookies %q", got.Status, got.Body, got.Header["Set-Cookie"])
	}
	// At home the same parent manages everything
	w.Login("Mama")
	if at := w.Get("/api/me").JSON()["at_home"]; at != true {
		t.Errorf("at home %v", at)
	}
	w.Get("/api/people").Want(200, "")
}

func TestOutsideCanStillChangeOwnColour(t *testing.T) {
	w := apitest.New(t, apitest.Access)
	w.AddPerson(apitest.Person{Name: "Mama", Parent: true, Email: "mama@example.ch"})
	w.Call("PATCH", "/api/me", map[string]any{"color": "#112233"}, apitest.Outside(w.CloudflareToken("mama@example.ch"))).
		Want(200, "")
	if color := w.Person("Mama").Color.String; color != "#112233" {
		t.Errorf("colour %q", color)
	}
}

func TestManagingPeopleFromOutsideNeedsCloudflare(t *testing.T) {
	w := apitest.New(t, nil)
	w.Login(apitest.Admin)
	w.Get("/api/people", apitest.Tunnel).Want(401, "not_logged_in")
}

// "Not sent", null and a value in each field, as the Python backend answered them (written by it into testdata).
func TestNullAndMissingInAPatch(t *testing.T) { wantPythonsAnswers(t, "testdata/patches.json") }

func TestNullAndMissingInATilePatch(t *testing.T) {
	wantPythonsAnswers(t, "testdata/tile_patches.json")
}

func wantPythonsAnswers(t *testing.T, file string) {
	t.Helper()
	raw, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	var cases []struct {
		Request string
		Before  map[string]any
		Body    json.RawMessage
		Status  int
		Answer  map[string]any
	}
	if err := json.Unmarshal(raw, &cases); err != nil {
		t.Fatal(err)
	}
	if len(cases) < 40 {
		t.Fatalf("only %d cases in the file", len(cases))
	}
	for _, c := range cases {
		w := apitest.New(t, nil)
		w.AddPerson(apitest.Person{Name: "Lena"})
		w.Exec("UPDATE people SET color = '#112233', language = 'en', theme = 'light', email = lower(name) || '@example.org'")
		w.Exec(`INSERT INTO tiles VALUES (1, 'Budget', 'B', 'https://budget.local.example.ch', 'https://budget.example.ch', 0,
			'budget', 1, ?)`, strings.Repeat("a", 64))
		w.Exec("INSERT INTO tile_access VALUES (1, 2, '2026-11-06 08:00:30.123456', '2026-11-06 08:00:30.123456')")
		method, path, _ := strings.Cut(c.Request, " ")
		for column, value := range c.Before {
			w.Exec("UPDATE people SET "+column+" = ? WHERE ? = '/api/people/' || id", value, path)
		}
		w.Login(apitest.Admin)
		got := w.Call(method, path, string(c.Body))
		if got.Status != c.Status || c.Answer != nil && !reflect.DeepEqual(got.JSON(), c.Answer) {
			t.Errorf("%s %s after %v: %d %s\nwant %d %v", c.Request, c.Body, c.Before, got.Status, got.Body, c.Status, c.Answer)
		}
	}
}

// onRead is a body that does something when it is read: after the guards, before the handler.
type onRead struct {
	io.Reader
	do func()
}

func (b onRead) Read(p []byte) (int, error) {
	b.do()
	return b.Reader.Read(p)
}

// callMeanwhile is Call, with something happening between the guards and the handler.
func callMeanwhile(d *apitest.Device, method, path, body string, do func()) *apitest.Response {
	r := d.Request(method, path, body)
	r.Body = io.NopCloser(onRead{strings.NewReader(body), do})
	return d.Do(r)
}

// What counts is what is stored when the change is, not when the request came: a login that ended meanwhile, or a
// parent who is none any more, changes nothing.
func TestAParentWhoIsNoneAnyMoreChangesNothing(t *testing.T) {
	for _, c := range []struct {
		meanwhile string
		status    int
		code      string
	}{
		{"UPDATE people SET role = 'CHILD' WHERE id = 1", 403, "parents_only"},
		{"UPDATE people SET active = 0 WHERE id = 1", 401, "not_logged_in"},
		{"UPDATE people SET token_version = token_version + 1 WHERE id = 1", 401, "not_logged_in"},
		{"DELETE FROM people WHERE id = 1", 401, "not_logged_in"},
	} {
		for _, change := range []struct{ method, path, body string }{
			{"POST", "/api/people", `{"name": "Tim", "pin": "1111"}`},
			{"PATCH", "/api/people/2", `{"name": "Tim"}`},
			{"PUT", "/api/people/2/pin", `{"pin": "1111"}`},
			{"POST", "/api/tiles", `{"name": "Essen", "local_url": "https://essen.local.example.ch"}`},
			{"PATCH", "/api/tiles/1", `{"name": "Essen"}`},
			{"PUT", "/api/tiles/order", `[2, 1]`},
		} {
			w := apitest.New(t, nil)
			lena := w.AddPerson(apitest.Person{Name: "Lena"})
			w.AddTile(apitest.Tile{Key: "budget"})
			w.AddTile(apitest.Tile{Key: "chat"})
			w.Login(apitest.Admin)
			callMeanwhile(w.Browser(), change.method, change.path, change.body, func() { w.Exec(c.meanwhile) }).
				Want(c.status, c.code)
			var people int
			if err := w.DB.QueryRow("SELECT count(*) FROM people WHERE id > 1").Scan(&people); err != nil || people != 1 ||
				!reflect.DeepEqual(w.Person("Lena"), lena) {
				t.Errorf("%s, %s: something changed (%v)", c.meanwhile, change.path, err)
			}
			tiles, err := q.New(w.DB).Tiles(t.Context())
			if err != nil || len(tiles) != 2 || tiles[0].Name != "Budget" || tiles[1].Name != "Chat" {
				t.Errorf("%s, %s: the tiles are %+v (%v)", c.meanwhile, change.path, tiles, err)
			}
		}
	}
	// A child who became a parent meanwhile
	for path, body := range map[string]string{"/api/people/2": `{"name": "Tim"}`, "/api/people/2/pin": `{"pin": "1111"}`} {
		w := apitest.New(t, nil)
		w.AddPerson(apitest.Person{Name: "Lena"})
		w.Login(apitest.Admin)
		method := map[bool]string{true: "PUT", false: "PATCH"}[strings.HasSuffix(path, "pin")]
		callMeanwhile(w.Browser(), method, path, body, func() { w.Exec("UPDATE people SET role = 'PARENT'") }).
			Want(403, "other_parent")
	}
}

// The same while the PIN for one's own address is checked, which takes a while.
func TestWhatChangedDuringThePINCheckCounts(t *testing.T) {
	for _, c := range []struct {
		meanwhile string
		status    int
		code      string
	}{
		{"UPDATE people SET role = 'CHILD' WHERE id = 1", 403, "parents_only"},
		{"UPDATE people SET active = 0 WHERE id = 1", 401, "not_logged_in"},
		{"UPDATE people SET token_version = token_version + 1 WHERE id = 1", 401, "not_logged_in"},
		{"UPDATE people SET pin_hash = 'new', token_version = token_version + 1 WHERE id = 1", 401, "wrong_pin"},
		{"UPDATE people SET email = 'new@example.org' WHERE id = 2", 409, "email_taken"},
		{"UPDATE people SET active = 0 WHERE id = 2", 400, "last_parent"},
		{"UPDATE people SET color = '#445566' WHERE id = 1", 200, ""},
	} {
		w := apitest.New(t, nil)
		w.AddPerson(apitest.Person{Name: "Mia", Parent: true})
		w.Login(apitest.Admin)
		verify := w.Pins.Verify
		w.Pins.Verify = func(pin, hash string) bool {
			w.Exec(c.meanwhile)
			return verify(pin, hash)
		}
		w.Call("PATCH", "/api/people/1", map[string]any{
			"email": "new@example.org", "current_pin": apitest.AdminPIN, "role": "CHILD",
		}).Want(c.status, c.code)
		admin := w.Person(apitest.Admin)
		if admin.EmailPending.Valid != (c.status == 200) {
			t.Errorf("%s: waiting %v", c.meanwhile, admin.EmailPending)
		}
		if c.status == 200 && admin.Color.String != "#445566" {
			t.Errorf("the other change is lost: %v", admin.Color)
		}
	}
}

// A change of one's look gives the browser new cookies: never ones that outlive a "log out everywhere" of that moment.
func TestALoginEndedMeanwhileIsntRevived(t *testing.T) {
	w := apitest.New(t, nil)
	w.Login(apitest.Admin)
	callMeanwhile(w.Browser(), "PATCH", "/api/me", `{"theme": "pastel"}`, func() {
		w.Exec("UPDATE people SET token_version = token_version + 1")
	})
	w.Get("/api/me").Want(401, "not_logged_in")
	w.Login(apitest.Admin)
	callMeanwhile(w.Browser(), "PATCH", "/api/me", `{"theme": "light"}`, func() { w.Exec("DELETE FROM people") }).
		Want(401, "not_logged_in")
}

// Once a change has begun it is finished, also when the client hangs up, as in Python.
func TestAChangeIsFinishedWhenTheClientHangsUp(t *testing.T) {
	stored := func(query string, want any) func(*testing.T, *apitest.World) {
		return func(t *testing.T, w *apitest.World) {
			t.Helper()
			var got any
			if err := w.DB.QueryRow(query).Scan(&got); err != nil || fmt.Sprint(got) != fmt.Sprint(want) {
				t.Errorf("%s: %v (%v), want %v", query, got, err, want)
			}
		}
	}
	for _, c := range []struct {
		method, path, body string
		finished           func(*testing.T, *apitest.World)
	}{
		{"POST", "/api/logout", "", stored("SELECT count(*) FROM ended_logins", 1)},
		{"POST", "/api/logout-everywhere", "", stored("SELECT token_version FROM people WHERE id = 1", 1)},
		{"PATCH", "/api/me", `{"theme": "pastel"}`, stored("SELECT theme FROM people WHERE id = 1", "pastel")},
		{"PUT", "/api/me/pin", `{"old_pin": "1234", "pin": "2468"}`, stored("SELECT token_version FROM people WHERE id = 1", 1)},
		{"POST", "/api/login", `{"name": "Lena", "pin": "5678"}`,
			stored("SELECT count(*) FROM known_devices WHERE person_id = 2", 1)},
		{"POST", "/api/people", `{"name": "Tim", "pin": "1111"}`, stored("SELECT name FROM people WHERE id = 3", "Tim")},
		{"PATCH", "/api/people/2", `{"name": "Lea"}`, stored("SELECT name FROM people WHERE id = 2", "Lea")},
		{"PATCH", "/api/people/1", `{"email": "new@example.org", "current_pin": "1234"}`,
			stored("SELECT count(*) FROM email_confirms WHERE person_id = 1", 1)},
		{"PUT", "/api/people/2/pin", `{"pin": "2468"}`, stored("SELECT token_version FROM people WHERE id = 2", 1)},
		{"DELETE", "/api/people/2", "", stored("SELECT count(*) FROM people", 1)},
		{"POST", "/api/pin-reset", `{"name": "Admin"}`, stored("SELECT count(*) FROM pin_resets", 1)},
	} {
		t.Run(c.method+" "+c.path, func(t *testing.T) {
			w := withMails(t)
			w.AddPerson(apitest.Person{Name: "Lena", Inactive: c.method == "DELETE"})
			w.Login(apitest.Admin)
			// Writing takes a moment, for the client to leave during it
			w.Exec("CREATE TABLE many (n)")
			w.Exec("INSERT INTO many WITH RECURSIVE i(n) AS (SELECT 1 UNION ALL SELECT n + 1 FROM i WHERE n < 3000) SELECT n FROM i")
			for _, write := range []string{"UPDATE ON people", "DELETE ON people", "INSERT ON ended_logins"} {
				w.Exec("CREATE TRIGGER slow_" + write[:6] + " BEFORE " + write +
					" BEGIN SELECT count(*) FROM many a, many b WHERE a.n + b.n = 0; END")
			}
			ctx, leave := context.WithCancel(t.Context())
			r := w.Request(c.method, c.path, nil).WithContext(ctx)
			if c.body != "" {
				r.Header.Set("Content-Type", "application/json")
				r.Body = io.NopCloser(onRead{strings.NewReader(c.body), leave})
				r.ContentLength = int64(len(c.body))
			} else {
				defer time.AfterFunc(50*time.Millisecond, leave).Stop()
			}
			if got := w.Do(r); got.Status >= 300 {
				t.Errorf("%d %s", got.Status, got.Body)
			}
			if ctx.Err() == nil {
				t.Error("finished before the client left: the test tells nothing")
			}
			c.finished(t, w)
		})
	}
}
