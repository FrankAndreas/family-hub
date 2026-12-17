package family_test

import (
	"database/sql"
	"testing"
	"time"

	"github.com/frankandreas/family-hub/backend/internal/apitest"
	"github.com/frankandreas/family-hub/backend/internal/db"
	"github.com/frankandreas/family-hub/backend/internal/family"
)

// whileChanging runs do while somebody else has made this change of the people, but stores it only a moment later: what
// do reads outside its own transaction is what was there before.
func whileChanging(t *testing.T, w *apitest.World, change string, do func()) {
	t.Helper()
	other, err := db.Open(w.Settings.DatabaseURL)
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	tx, err := other.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if _, err := tx.Exec(change); err != nil {
		t.Fatal(err)
	}
	stored := make(chan error, 1)
	time.AfterFunc(200*time.Millisecond, func() { stored <- tx.Commit() })
	do()
	if err := <-stored; err != nil {
		t.Fatal(err)
	}
}

// A link is for the person as they are when it is made: an address cleared or replaced at that moment ended the open
// links, and a new one mustn't go to it.
func TestALinkIsForThePersonAsStoredWhenItIsMade(t *testing.T) {
	setUp := func(t *testing.T) (*apitest.World, *family.People) {
		w := apitest.New(t, apitest.MailsOn)
		w.Exec("UPDATE people SET email = 'old@example.org', email_pending = 'waiting@example.org'")
		return w, family.New(w.DB, w.Settings, w.Pins, w.Mailer, w.Now)
	}
	count := func(t *testing.T, w *apitest.World, table string, want int) {
		t.Helper()
		var n int
		if err := w.DB.QueryRow("SELECT count(*) FROM " + table).Scan(&n); err != nil || n != want {
			t.Errorf("%d links in %s (%v), want %d", n, table, err, want)
		}
	}
	for change, to := range map[string]string{
		"UPDATE people SET email = NULL":              "",
		"UPDATE people SET active = 0":                "",
		"UPDATE people SET email = 'new@example.org'": "new@example.org",
	} {
		t.Run("RequestReset, "+change, func(t *testing.T) {
			w, people := setUp(t)
			whileChanging(t, w, change, func() {
				if err := people.RequestReset(t.Context(), "Admin"); err != nil {
					t.Error(err)
				}
			})
			mails := w.Mails()
			if to == "" {
				count(t, w, "pin_resets", 0)
				if len(mails) != 0 {
					t.Errorf("a mail to %q", mails[0].To)
				}
			} else if len(mails) != 1 || mails[0].To[0] != to {
				t.Errorf("mails %+v, want one to %s", mails, to)
			}
		})
	}
	t.Run("ResetLink", func(t *testing.T) {
		w, people := setUp(t)
		whileChanging(t, w, "UPDATE people SET active = 0", func() {
			if _, link, ok, err := people.ResetLink(t.Context(), "Admin"); link != "" || ok || err != nil {
				t.Errorf("%q %v %v, want none", link, ok, err)
			}
		})
		count(t, w, "pin_resets", 0)
	})
	t.Run("ConfirmLink", func(t *testing.T) {
		w, people := setUp(t)
		whileChanging(t, w, "UPDATE people SET email_pending = NULL", func() {
			if _, link, ok, err := people.ConfirmLink(t.Context(), "Admin"); link != "" || ok || err != nil {
				t.Errorf("%q %v %v, want none", link, ok, err)
			}
		})
		count(t, w, "email_confirms", 0)
		w.Exec("UPDATE people SET email_pending = 'waiting@example.org'")
		whileChanging(t, w, "UPDATE people SET email_pending = 'other@example.org'", func() {
			if _, _, ok, err := people.ConfirmLink(t.Context(), "Admin"); !ok || err != nil {
				t.Errorf("%v %v, want a link", ok, err)
			}
		})
		var email sql.NullString
		if err := w.DB.QueryRow("SELECT email FROM email_confirms").Scan(&email); err != nil || email.String != "other@example.org" {
			t.Errorf("confirms %q (%v)", email.String, err)
		}
	})
}
