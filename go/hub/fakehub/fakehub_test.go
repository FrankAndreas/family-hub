package fakehub_test

import (
	"encoding/json"
	"os"
	"reflect"
	"testing"

	"github.com/frankandreas/family-hub/go/hub"
	"github.com/frankandreas/family-hub/go/hub/fakehub"
)

// TestGoFakeAnswersLikeThePythonFake compares the raw answers (status and JSON) with the ones the Python fake gave
// (testdata/dump_python_fake.py writes the golden file).
func TestGoFakeAnswersLikeThePythonFake(t *testing.T) {
	raw, err := os.ReadFile("testdata/python_fake_answers.json")
	if err != nil {
		t.Fatal(err)
	}
	var golden []struct {
		Caller  string            `json:"caller"`
		Headers map[string]string `json:"headers"`
		Path    string            `json:"path"`
		Status  int               `json:"status"`
		Body    any               `json:"body"`
	}
	if err := json.Unmarshal(raw, &golden); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HUB_APP_KEY", "budget")
	client := &hub.Client{DefaultAppKey: "survey"}
	fake := fakehub.New(client)
	fake.Add("Mama", "PARENT", fakehub.Color("#f59e0b"), fakehub.ID(5))
	fake.Add("anna", "CHILD", fakehub.ID(2))
	fake.Add("Lena", "CHILD", fakehub.ID(9), fakehub.Language("en"), fakehub.Theme("daely"))
	fake.Add("Max", "CHILD", fakehub.NoAccess(), fakehub.ID(3))
	fake.Renewing("Lena")
	if len(golden) < 100 {
		t.Fatalf("golden file too small: %d", len(golden))
	}
	for _, g := range golden {
		status, body, err := fake.Transport(g.Path, g.Headers)
		if err != nil {
			t.Fatalf("%s %s: %v", g.Caller, g.Path, err)
		}
		var got any
		if body != nil {
			if err := json.Unmarshal(body, &got); err != nil {
				t.Fatalf("%s %s: %v", g.Caller, g.Path, err)
			}
		}
		if status != g.Status || !reflect.DeepEqual(got, g.Body) {
			t.Errorf("%s %s: got %d %v, Python gave %d %v", g.Caller, g.Path, status, got, g.Status, g.Body)
		}
	}
}

func TestChangingAnUnknownPersonFailsLoudly(t *testing.T) {
	fake := fakehub.New(&hub.Client{DefaultAppKey: "survey"})
	for name, change := range map[string]func(){
		"rename":      func() { fake.Rename("Nobody", "Someone") },
		"SetRole":     func() { fake.SetRole("Nobody", "PARENT") },
		"SetLanguage": func() { fake.SetLanguage("Nobody", "en") },
		"SetTheme":    func() { fake.SetTheme("Nobody", "daely") },
	} {
		func() {
			defer func() {
				if recover() == nil {
					t.Errorf("%s: no panic", name)
				}
			}()
			change()
		}()
	}
}

func TestASharedAddressReachesTheClient(t *testing.T) {
	t.Setenv("HUB_APP_KEY", "survey")
	client := &hub.Client{DefaultAppKey: "survey"}
	h := fakehub.New(client)
	token := h.Add("Mia", "PARENT", fakehub.Email("mia@example.org"))
	h.Add("Ben", "CHILD")

	// Not shared by default: the key is absent
	found, err := client.FetchSession(hub.Login{Token: token})
	if err != nil || found.Person.EmailShared || found.Person.Email != "" {
		t.Fatalf("not shared: %+v, %v", found.Person, err)
	}

	h.ShareEmails(true)
	found, err = client.FetchSession(hub.Login{Token: token})
	if err != nil || !found.Person.EmailShared || found.Person.Email != "mia@example.org" {
		t.Fatalf("shared: %+v, %v", found.Person, err)
	}
	people, err := client.FetchPeople(hub.Login{Token: token})
	if err != nil || len(people) != 2 {
		t.Fatalf("people %+v, %v", people, err)
	}
	for _, p := range people {
		wantAddress := map[string]string{"Mia": "mia@example.org", "Ben": ""}[p.Name]
		if !p.EmailShared || p.Email != wantAddress {
			t.Fatalf("%s: %+v", p.Name, p)
		}
	}
}
