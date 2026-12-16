package apitest_test

import (
	"testing"

	"github.com/frankandreas/family-hub/backend/internal/apitest"
	"github.com/frankandreas/family-hub/backend/internal/auth"
)

func TestBrowsersShareNothing(t *testing.T) {
	// Also with the cookie for every app at home
	for _, domain := range []string{"", "local.example.ch"} {
		w := apitest.New(t, map[string]string{"COOKIE_DOMAIN": domain})
		w.AddPerson(apitest.Person{Name: "Lena"})
		other, third := w.Device(), w.Device()
		w.Login(apitest.Admin)
		other.Login("Lena")
		if mine, others := w.Get("/api/me").JSON()["name"], other.Get("/api/me").JSON()["name"]; mine != "Admin" || others != "Lena" {
			t.Errorf("%v and %v, want Admin and Lena", mine, others)
		}
		third.Get("/api/me").Want(401, "not_logged_in")
		other.SetCookie(auth.SessionCookie, "")
		other.Get("/api/me").Want(401, "not_logged_in")
	}
}

func TestAddTile(t *testing.T) {
	w := apitest.New(t, nil)
	lena := w.AddPerson(apitest.Person{Name: "Lena"})
	w.AddTile(apitest.Tile{Key: "chat", CFAudience: "aud-of-chat"}, w.Person(apitest.Admin))
	id := w.AddTile(apitest.Tile{Key: "budget"}, lena)
	var name, url, person string
	var audience *string
	if err := w.DB.QueryRow(`SELECT t.name, t.local_url, t.cf_audience, p.name FROM tiles t
		JOIN tile_access a ON a.tile_id = t.id JOIN people p ON p.id = a.person_id WHERE t.id = ?`, id,
	).Scan(&name, &url, &audience, &person); err != nil {
		t.Fatal(err)
	}
	if name != "Budget" || url != "https://budget.local.example.ch" || audience != nil || person != "Lena" {
		t.Errorf("%s at %s (%v) for %s", name, url, audience, person)
	}
}
