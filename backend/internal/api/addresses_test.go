package api_test

import (
	"strings"
	"testing"
	"time"

	"github.com/frankandreas/family-hub/backend/internal/apitest"
)

// An e-mail address counts only once a link mailed to it was opened: a parent can't hand someone else's address (their
// Cloudflare login, their reset channel) to a child or a new person (security review 2026-10-30, a deferred minor).
// Invented people and addresses. A comment above a test names the review it came from, if any.

// add adds a person through the API.
func add(t *testing.T, d *apitest.Device, name string, fields map[string]any) (id int64) {
	t.Helper()
	body := map[string]any{"name": name, "pin": apitest.PersonPIN, "role": "CHILD"}
	for field, value := range fields {
		body[field] = value
	}
	got := d.Call("POST", "/api/people", body)
	if got.Status != 201 {
		t.Fatalf("%s: %d %s", name, got.Status, got.Body)
	}
	var added struct{ ID int64 }
	got.Decode(&added)
	return added.ID
}

func email(address any) map[string]any { return map[string]any{"email": address} }

func confirmEmail(d *apitest.Device, token string) *apitest.Response {
	return d.Call("POST", "/api/email-confirm", map[string]string{"token": token})
}

// wantEmails checks the person's address and the one that waits; "" is none.
func wantEmails(t *testing.T, w *apitest.World, name, confirmed, pending string) {
	t.Helper()
	p := w.Person(name)
	if p.Email.String != confirmed || p.Email.Valid != (confirmed != "") ||
		p.EmailPending.String != pending || p.EmailPending.Valid != (pending != "") {
		t.Errorf("%s: %v, waiting %v; want %q, %q", name, p.Email, p.EmailPending, confirmed, pending)
	}
}

func TestNewAddressCountsAfterConfirmation(t *testing.T) {
	w := apitest.New(t, apitest.MailsOn)
	w.Login(apitest.Admin)
	add(t, w.Browser(), "Lena", email("lena@example.org"))
	wantEmails(t, w, "Lena", "", "lena@example.org")
	token := w.LastLink("confirm-email")
	mail := w.Mails()[0]
	want := "Hallo Lena\n\nIm Familien-Hub wurde diese Adresse für dich eingetragen. Mit diesem Link bestätigst du sie:" +
		"\n\nhttps://home.local.example.ch/confirm-email#token=" + token + "\n\nEr funktioniert nur zu Hause und 24 Stunden " +
		"lang. Kennst du den Familien-Hub nicht, lösche diese E-Mail einfach: ohne Bestätigung gilt die Adresse nicht."
	if mail.To[0] != "lena@example.org" || mail.Subject != "Familien-Hub: E-Mail-Adresse bestätigen" || mail.Text != want {
		t.Errorf("%+v\nwant %s", mail, want)
	}
	// Not yet a way back in
	ask(w.Device(), "Lena")
	if got := w.Mails(); len(got) != 1 {
		t.Errorf("%d mails", len(got))
	}
	if got := confirmEmail(w.Device(), token); got.Status != 200 || got.JSON()["ok"] != true {
		t.Errorf("%d %s", got.Status, got.Body)
	}
	wantEmails(t, w, "Lena", "lena@example.org", "")
	confirmEmail(w.Device(), token).Want(400, "email_link_invalid")
}

func TestTheConfirmationInEnglish(t *testing.T) {
	w := apitest.New(t, apitest.MailsOn)
	w.Login(apitest.Admin)
	add(t, w.Browser(), "Lena", map[string]any{"email": "lena@example.org", "language": "en"})
	token := w.LastLink("confirm-email")
	mail := w.Mails()[0]
	want := "Hello Lena\n\nThis address was entered for you in the family hub. Use this link to confirm it:\n\n" +
		"https://home.local.example.ch/confirm-email#token=" + token + "\n\nIt only works at home, for 24 hours. If you " +
		"don't know the family hub, just delete this e-mail: without confirmation the address doesn't count."
	if mail.Subject != "Family hub: confirm your e-mail address" || mail.Text != want {
		t.Errorf("%+v\nwant %s", mail, want)
	}
}

func TestConfirmLinkExpires(t *testing.T) {
	w := apitest.New(t, apitest.MailsOn)
	w.Login(apitest.Admin)
	start := time.Now()
	w.SetNow(start)
	add(t, w.Browser(), "Lena", email("lena@example.org"))
	w.SetNow(start.Add(24*time.Hour + time.Second))
	confirmEmail(w.Device(), w.LastLink("confirm-email")).Want(400, "email_link_invalid")
	wantEmails(t, w, "Lena", "", "lena@example.org")
}

func TestClearingAnAddressIsImmediate(t *testing.T) {
	w := apitest.New(t, apitest.MailsOn)
	w.Login(apitest.Admin)
	w.AddPerson(apitest.Person{Name: "Lena", Email: "lena@example.org"})
	if got := w.Call("PATCH", "/api/people/2", email(nil)); got.Status != 200 || got.JSON()["email"] != nil {
		t.Errorf("%d %s", got.Status, got.Body)
	}
	wantEmails(t, w, "Lena", "", "")
}

func TestAddressTakenMeanwhile(t *testing.T) {
	w := apitest.New(t, apitest.MailsOn)
	w.Login(apitest.Admin)
	add(t, w.Browser(), "Lena", email("same@example.org"))
	lena := w.LastLink("confirm-email")
	add(t, w.Browser(), "Max", email("same@example.org"))
	confirmEmail(w.Device(), w.LastLink("confirm-email")).Want(200, "")
	confirmEmail(w.Device(), lena).Want(409, "email_taken")
	wantEmails(t, w, "Lena", "", "same@example.org")
}

func TestConfirmNotThroughTheTunnel(t *testing.T) {
	w := apitest.New(t, apitest.MailsOn)
	w.Login(apitest.Admin)
	add(t, w.Browser(), "Lena", email("lena@example.org"))
	token := w.LastLink("confirm-email")
	w.Call("POST", "/api/email-confirm", map[string]string{"token": token}, apitest.Tunnel).Want(403, "login_at_home_only")
	confirmEmail(w.Device(), token).Want(200, "")
}

func TestSavingAgainWithTheWaitingAddressChangesNothing(t *testing.T) {
	w := apitest.New(t, apitest.MailsOn)
	w.Login(apitest.Admin)
	w.Call("PATCH", "/api/people/1", map[string]any{"email": "admin@example.org", "current_pin": "1234"}).Want(200, "")
	sent := len(w.Mails())
	// The form sends the address it shows: the waiting one; no PIN needed, and no new mail
	again := w.Call("PATCH", "/api/people/1", map[string]any{"email": "Admin@Example.org", "color": "#123456"})
	if again.Status != 200 || again.JSON()["email_pending"] != "admin@example.org" || again.JSON()["color"] != "#123456" {
		t.Errorf("%d %s", again.Status, again.Body)
	}
	if now := len(w.Mails()); sent != 1 || now != 1 {
		t.Errorf("%d mails, then %d", sent, now)
	}
	// The link still works
	confirmEmail(w.Device(), w.LastLink("confirm-email")).Want(200, "")
}

// Hub hardening (spec 2026-10-30), part 2
func TestOwnEmailNeedsPIN(t *testing.T) {
	w := apitest.New(t, nil)
	w.Login(apitest.Admin)
	change := func(id string, body map[string]any) *apitest.Response {
		return w.Call("PATCH", "/api/people/"+id, body)
	}
	change("1", email("admin@example.org")).Want(400, "pin_needed")
	change("1", map[string]any{"email": "admin@example.org", "current_pin": "0000"}).Want(401, "wrong_pin")
	// It counts like a wrong PIN at the login
	if tries := w.Person("Admin").FailedLogins; tries != 1 {
		t.Errorf("%d wrong PINs", tries)
	}
	wantEmails(t, w, "Admin", "", "")
	right := change("1", map[string]any{"email": "admin@example.org", "current_pin": "1234"})
	if right.Status != 200 || right.JSON()["email_pending"] != "admin@example.org" {
		t.Errorf("%d %s", right.Status, right.Body)
	}
	add(t, w.Browser(), "Lena", nil)
	change("2", email("lena@example.org")).Want(200, "")
	// An inner part of the form: the address stays as it is
	w.Exec("UPDATE people SET email = 'admin@example.org', email_pending = NULL WHERE id = 1")
	change("1", map[string]any{"email": "admin@example.org", "name": "Papa"}).Want(200, "")
}

// Second check (tests review 2026-11-07): a new address ends the old links, but even an open one only confirms the
// address that is still waiting
func TestALinkConfirmsOnlyTheWaitingAddress(t *testing.T) {
	w := apitest.New(t, apitest.MailsOn)
	w.Login(apitest.Admin)
	id := add(t, w.Browser(), "Lena", email("lena@example.org"))
	for _, meanwhile := range []string{
		"UPDATE people SET email_pending = 'other@example.org' WHERE id = ?",
		"UPDATE people SET email_pending = NULL WHERE id = ?",
		"UPDATE people SET email_pending = 'lena@example.org', active = 0 WHERE id = ?",
	} {
		token := w.LastLink("confirm-email")
		w.Exec("UPDATE email_confirms SET used_at = NULL")
		w.Exec(meanwhile, id)
		confirmEmail(w.Device(), token).Want(400, "email_link_invalid")
		if w.Person("Lena").Email.Valid {
			t.Errorf("%s: confirmed", meanwhile)
		}
	}
}

func TestANewAddressEndsTheLinkToTheOldOne(t *testing.T) {
	for _, next := range []any{"new@example.org", nil} {
		w := apitest.New(t, apitest.MailsOn)
		w.Login(apitest.Admin)
		add(t, w.Browser(), "Lena", email("lena@example.org"))
		token := w.LastLink("confirm-email")
		w.Call("PATCH", "/api/people/2", email(next)).Want(200, "")
		// Even when the old one waits again
		w.Exec("UPDATE people SET email_pending = 'lena@example.org' WHERE id = 2")
		confirmEmail(w.Device(), token).Want(400, "email_link_invalid")
	}
}

// Functional review 2026-11-07: the "link expired" message says to save the address again, so that sends a new link
func TestSavingTheWaitingAddressAgainAfterTheLinkExpired(t *testing.T) {
	w := apitest.New(t, apitest.MailsOn)
	start := time.Now()
	w.SetNow(start)
	w.Login(apitest.Admin)
	add(t, w.Browser(), "Lena", email("lena@example.org"))
	w.SetNow(start.Add(24*time.Hour + time.Second))
	w.Call("PATCH", "/api/people/2", email("lena@example.org")).Want(200, "")
	if got := w.Mails(); len(got) != 2 {
		t.Fatalf("%d mails", len(got))
	}
	confirmEmail(w.Device(), w.LastLink("confirm-email")).Want(200, "")
	// While a link works, saving the form sends nothing more
	w.Call("PATCH", "/api/people/2", email("max@example.org")).Want(200, "")
	w.Call("PATCH", "/api/people/2", map[string]any{"email": "max@example.org", "color": "#123456"}).Want(200, "")
	if got := w.Mails(); len(got) != 3 {
		t.Errorf("%d mails", len(got))
	}
}

// What counts as an address, and what doesn't; Cloudflare's "Lena@Example.ch" is the same person as "lena@example.ch".
func TestWhatAnAddressIs(t *testing.T) {
	w := apitest.New(t, nil)
	w.Login(apitest.Admin)
	w.AddPerson(apitest.Person{Name: "Lena"})
	// The address of somebody new is the same as a changed one
	added := func(address string) *apitest.Response {
		return w.Call("POST", "/api/people", map[string]any{"name": "Tim", "pin": "1111", "email": address})
	}
	for _, good := range []string{"a@b.c", "Weiß@Example.ch", "a+b@x.y.z", strings.Repeat("ß", 250) + "@b.c"} {
		if got := w.Call("PATCH", "/api/people/2", email(good)); got.Status != 200 {
			t.Errorf("%q: %d %s", good, got.Status, got.Body)
		}
		if got := added(good); got.Status != 201 {
			t.Errorf("%q, somebody new: %d %s", good, got.Status, got.Body)
		}
		w.Exec("DELETE FROM people WHERE name = 'Tim'")
	}
	w.Call("PATCH", "/api/people/2", email("Weiß@Example.ch"))
	wantEmails(t, w, "Lena", "", "weiss@example.ch")
	for _, bad := range []string{"", "a", "a@b", "a b@c.d", "a@b.c\n", "a@b@c.d", "a@b. ", "a@b.c ",
		strings.Repeat("ß", 251) + "@b.c"} {
		for _, got := range []*apitest.Response{w.Call("PATCH", "/api/people/2", email(bad)), added(bad)} {
			if got.Status != 422 || bad != "" && strings.Contains(string(got.Body), bad+`"`) {
				t.Errorf("%q: %d %s", bad, got.Status, got.Body)
			}
		}
	}
}
