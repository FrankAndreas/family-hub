package api_test

import (
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/frankandreas/family-hub/go/hub"
	"github.com/frankandreas/family-hub/go/hub/fakehub"

	"github.com/frankandreas/family-hub/backend/internal/apitest"
)

// The same requests answered by this hub and by the fake one the Go apps test with, so the fake can't drift from the
// hub. The Python fake is tied to the Go one by a golden file (go/hub/fakehub).
func TestTheGoFakeAnswersAsTheHub(t *testing.T) {
	for _, shareEmail := range []bool{false, true} {
		w := apitest.New(t, apitest.Access)
		start := time.Now().Truncate(time.Second)
		// In neither order of their ids: the list is by name, regardless of case
		mama := w.AddPerson(apitest.Person{Name: "Mama", Parent: true, Email: "mama@example.ch", Color: "#f59e0b"})
		anna := w.AddPerson(apitest.Person{Name: "anna"})
		lena := w.AddPerson(apitest.Person{Name: "Lena", Email: "lena@example.org"})
		max := w.AddPerson(apitest.Person{Name: "Max"})
		w.AddTile(apitest.Tile{Key: "budget"}, mama, anna, lena)
		w.Exec("UPDATE tiles SET share_email = ?", shareEmail)

		fake := fakehub.New(&hub.Client{DefaultAppKey: "budget"})
		fake.Add("Mama", "PARENT", fakehub.Color("#f59e0b"), fakehub.ID(int(mama.ID)))
		fake.Add("anna", "CHILD", fakehub.ID(int(anna.ID)))
		fake.Add("Lena", "CHILD", fakehub.ID(int(lena.ID)))
		fake.Add("Max", "CHILD", fakehub.NoAccess(), fakehub.ID(int(max.ID)))
		fake.Renewing("Lena")
		emails := map[any]any{"Mama": "mama@example.ch", "Lena": "lena@example.org"}

		// Lena's login is in its last week
		w.SetNow(start.Add(-27 * 24 * time.Hour))
		lenasToken := sessionToken(t, w, lena)
		w.SetNow(start)
		mamasToken := sessionToken(t, w, mama)
		type caller struct {
			name       string
			real, fake apitest.Headers
		}
		outside := func(name, email string) caller {
			return caller{name + " outside", apitest.Outside(w.CloudflareToken(email)), apitest.Outside(fakehub.CloudflareToken(name))}
		}
		callers := []caller{
			{"Mama", bearer(mamasToken), bearer(fakehub.Token("Mama"))},
			{"Lena", bearer(lenasToken), bearer(fakehub.Token("Lena"))},
			{"Max", bearer(sessionToken(t, w, max)), bearer(fakehub.Token("Max"))},
			{"made up", bearer("made-up"), bearer("made-up")},
			{"nobody", nil, nil},
			outside("Mama", "mama@example.ch"), outside("Lena", "lena@example.org"),
			// A hub token there counts for nothing
			{"Mama's hub token outside", both(apitest.Tunnel, bearer(mamasToken)), both(apitest.Tunnel, bearer(fakehub.Token("Mama")))},
		}
		for _, c := range callers {
			for _, path := range []string{"/api/session", "/api/session?app=budget", "/api/session?app=nope",
				"/api/apps/budget/people", "/api/apps/nope/people"} {
				status, raw, err := fake.Transport(path, c.fake)
				if err != nil {
					t.Fatal(err)
				}
				got := w.Get(path, c.real)
				name := fmt.Sprintf("%s as %s (addresses shared: %v)", path, c.name, shareEmail)
				if got.Status != status {
					t.Errorf("%s: %d, the fake %d", name, got.Status, status)
				}
				if got.Status != 200 || status != 200 {
					// The client reads no more of an error than its status
					continue
				}
				var real, want any
				got.Decode(&real)
				if err := json.Unmarshal(raw, &want); err != nil {
					t.Fatal(err)
				}
				if shareEmail && strings.Contains(path, "budget") {
					// The Go fake has no addresses: they are all that may differ
					addEmails(want, emails)
				}
				if !reflect.DeepEqual(real, want) {
					t.Errorf("%s: %v, the fake %v", name, real, want)
				}
			}
		}
	}
}

// addEmails puts the addresses into an answer's people, null for those without one.
func addEmails(answer any, emails map[any]any) {
	switch answer := answer.(type) {
	case []any:
		for _, person := range answer {
			addEmails(person, emails)
		}
	case map[string]any:
		if person, there := answer["person"]; there {
			addEmails(person, emails)
		} else {
			answer["email"] = emails[answer["name"]]
		}
	}
}
