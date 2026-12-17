package api_test

import (
	"bytes"
	"errors"
	"log/slog"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/crypto/bcrypt"

	"github.com/frankandreas/family-hub/backend/internal/apitest"
	"github.com/frankandreas/family-hub/backend/internal/mailer"
)

// A forgotten PIN: a reset link by e-mail (spec 2026-10-30 hub hardening, part 3). Invented people and addresses. A
// comment above a test names the review it came from, if any.

// withMails is a hub that sends mails; the Admin has an address.
func withMails(t *testing.T) *apitest.World {
	t.Helper()
	w := apitest.New(t, apitest.MailsOn)
	w.Exec("UPDATE people SET email = 'admin@example.org'")
	return w
}

func ask(d *apitest.Device, name string) *apitest.Response {
	return d.Call("POST", "/api/pin-reset", map[string]string{"name": name})
}

func confirmReset(d *apitest.Device, token string) *apitest.Response {
	return d.Call("POST", "/api/pin-reset/confirm", map[string]string{"token": token, "pin": "2468"})
}

// recipients are whom the mails went to.
func recipients(mails []mailer.Mail) (found []string) {
	for _, mail := range mails {
		found = append(found, mail.To...)
	}
	return found
}

func TestSameAnswerForEveryone(t *testing.T) {
	w := withMails(t)
	w.AddPerson(apitest.Person{Name: "Lena"})
	w.AddPerson(apitest.Person{Name: "Tim", Email: "tim@example.org", Inactive: true})
	same := func(name string) {
		t.Helper()
		if got := ask(w.Device(), name); got.Status != 200 || string(got.Body) != "{\"ok\":true}\n" ||
			got.Header["Set-Cookie"] != nil {
			t.Errorf("%s: %d %s", name, got.Status, got.Body)
		}
	}
	for _, name := range []string{"Admin", "Nobody", "Lena", "Tim"} {
		same(name)
	}
	if got := recipients(w.Mails()); !slices.Equal(got, []string{"admin@example.org"}) {
		t.Errorf("mails to %q", got)
	}
	w.FailMails(errors.New("mail server down"))
	same("Admin")
}

// As in Python: a database that can't be read is a 500, where it is asked.
func TestADatabaseFaultIsNoSilentReset(t *testing.T) {
	w := withMails(t)
	w.Exec("ALTER TABLE pin_resets RENAME TO gone")
	ask(w.Device(), "Admin").Want(500, "unexpected error occurred")
	ask(w.Device(), "Nobody").Want(200, "")
	confirmReset(w.Device(), "nonsense").Want(500, "unexpected error occurred")
	w.Exec("ALTER TABLE people RENAME TO gone_people")
	ask(w.Device(), "Nobody").Want(500, "unexpected error occurred")
	// Without mails nothing is looked up
	w = apitest.New(t, nil)
	w.Exec("ALTER TABLE people RENAME TO gone")
	ask(w.Device(), "Nobody").Want(200, "")
}

func TestNameInAnotherCase(t *testing.T) {
	w := withMails(t)
	ask(w.Device(), "  admin ")
	if got := w.Mails(); len(got) != 1 {
		t.Errorf("%d mails", len(got))
	}
}

func TestThreePerHour(t *testing.T) {
	w := withMails(t)
	for range 4 {
		ask(w.Device(), "Admin").Want(200, "")
	}
	if got := w.Mails(); len(got) != 3 {
		t.Errorf("%d mails", len(got))
	}
}

func TestLinkWorksOnceAndEndsOthers(t *testing.T) {
	w := withMails(t)
	w.Login(apitest.Admin)
	ask(w.Device(), "Admin")
	ask(w.Device(), "Admin")
	mails := w.Mails()
	first, second := apitest.LinkToken(t, "reset-pin", mails[0].Text), apitest.LinkToken(t, "reset-pin", mails[1].Text)
	if got := confirmReset(w.Device(), second); got.Status != 200 || got.JSON()["ok"] != true {
		t.Errorf("%d %s", got.Status, got.Body)
	}
	confirmReset(w.Device(), second).Want(400, "reset_link_invalid")
	confirmReset(w.Device(), first).Want(400, "reset_link_invalid")
	// The new PIN ended the old login
	w.Get("/api/me").Want(401, "not_logged_in")
	w.Login(apitest.Admin, "2468")
}

func TestLinkExpires(t *testing.T) {
	w := withMails(t)
	start := time.Now()
	w.SetNow(start)
	ask(w.Device(), "Admin")
	w.SetNow(start.Add(30*time.Minute + time.Second))
	confirmReset(w.Device(), w.LastLink("reset-pin")).Want(400, "reset_link_invalid")
	w.Login(apitest.Admin)
}

func TestResetLiftsTheLock(t *testing.T) {
	w := withMails(t)
	for range 5 {
		w.Device().TryLogin(apitest.Admin, "0000")
	}
	w.Device().TryLogin(apitest.Admin, apitest.AdminPIN).Want(429, "")
	ask(w.Device(), "Admin")
	confirmReset(w.Device(), w.LastLink("reset-pin")).Want(200, "")
	w.Login(apitest.Admin, "2468")
}

func TestResetNotThroughTheTunnel(t *testing.T) {
	w := withMails(t)
	w.Call("POST", "/api/pin-reset", map[string]string{"name": "Admin"}, apitest.Tunnel).Want(403, "login_at_home_only")
	if got := w.Mails(); len(got) != 0 {
		t.Errorf("%d mails", len(got))
	}
	ask(w.Device(), "Admin")
	token := w.LastLink("reset-pin")
	w.Call("POST", "/api/pin-reset/confirm", map[string]string{"token": token, "pin": "2468"}, apitest.Tunnel).
		Want(403, "login_at_home_only")
	confirmReset(w.Device(), token).Want(200, "")
}

func TestMailsOffWithoutSettings(t *testing.T) {
	w := apitest.New(t, nil)
	w.Exec("UPDATE people SET email = 'admin@example.org'")
	if got := w.Get("/api/config").JSON()["mails"]; got != false {
		t.Errorf("mails %v", got)
	}
	ask(w.Device(), "Admin").Want(200, "")
	if got := w.Mails(); len(got) != 0 {
		t.Errorf("%d mails", len(got))
	}
}

func TestNothingSecretInLogs(t *testing.T) {
	w := withMails(t)
	var logged bytes.Buffer
	slog.SetDefault(slog.New(slog.NewTextHandler(&logged, &slog.HandlerOptions{Level: slog.LevelDebug})))
	ask(w.Device(), "Admin")
	token := w.LastLink("reset-pin")
	w.FailMails(errors.New("no mail to admin@example.org: " + token))
	ask(w.Device(), "Admin")
	w.Mails()
	confirmReset(w.Device(), token).Want(200, "")
	confirmReset(w.Device(), token).Want(400, "")
	text := logged.String()
	if strings.Contains(text, token) || strings.Contains(text, "reset-pin") || strings.Contains(text, "@example.org") {
		t.Errorf("logged %q", text)
	}
	if !strings.Contains(text, `msg="PIN reset mail failed" error=*errors.errorString`) {
		t.Errorf("logged %q, want the failed mail", text)
	}
}

func TestMailInPersonLanguage(t *testing.T) {
	w := withMails(t)
	lena := w.AddPerson(apitest.Person{Name: "Lena {link}", Email: "lena@example.org"})
	w.Exec("UPDATE people SET language = 'en' WHERE id = ?", lena.ID)
	ask(w.Device(), "Lena {link}")
	ask(w.Device(), "Admin")
	mails := w.Mails()
	if len(mails) != 2 {
		t.Fatalf("%d mails", len(mails))
	}
	link := "https://home.local.example.ch/reset-pin#token="
	for i, want := range []struct{ subject, text string }{
		{"Family hub: new PIN", "Hello Lena {link}\n\nUse this link to set a new PIN for the family hub:\n\n" + link +
			"TOKEN\n\nIt only works at home, for 30 minutes. If you didn't ask for a new PIN, just delete this e-mail."},
		{"Familien-Hub: neue PIN", "Hallo Admin\n\nMit diesem Link setzt du eine neue PIN für den Familien-Hub:\n\n" + link +
			"TOKEN\n\nEr funktioniert nur zu Hause und 30 Minuten lang. Hast du keine neue PIN verlangt, kannst du diese " +
			"E-Mail einfach löschen."},
	} {
		text := strings.ReplaceAll(mails[i].Text, apitest.LinkToken(t, "reset-pin", mails[i].Text), "TOKEN")
		if mails[i].Subject != want.subject || text != want.text || mails[i].From != "hub@example.org" {
			t.Errorf("%+v\nwant %s\n%s", mails[i], want.subject, want.text)
		}
	}
}

// Security review 2026-10-30, finding 3: a new address is the answer to a mailbox someone else reads, so the links
// already sent there must stop working; so must a deactivated person's, even if they come back within the half hour
func TestLinksEndWithANewAddress(t *testing.T) {
	for _, email := range []any{"new@example.org", nil} {
		w := withMails(t)
		ask(w.Device(), "Admin")
		token := w.LastLink("reset-pin")
		w.Login(apitest.Admin)
		w.Call("PATCH", "/api/people/1", map[string]any{"email": email, "current_pin": apitest.AdminPIN}).Want(200, "")
		confirmReset(w.Device(), token).Want(400, "reset_link_invalid")
	}
}

func TestLinksEndWhenDeactivated(t *testing.T) {
	w := withMails(t)
	w.AddPerson(apitest.Person{Name: "Lena", Email: "lena@example.org"})
	ask(w.Device(), "Lena")
	token := w.LastLink("reset-pin")
	w.Login(apitest.Admin)
	for _, active := range []bool{false, true} {
		w.Call("PATCH", "/api/people/2", map[string]any{"active": active}).Want(200, "")
	}
	confirmReset(w.Device(), token).Want(400, "reset_link_invalid")
}

// Second check (tests review 2026-11-07): deactivating ends the links, but even an open one doesn't work for someone who
// is no longer active
func TestNoNewPINForSomeoneInactive(t *testing.T) {
	w := withMails(t)
	lena := w.AddPerson(apitest.Person{Name: "Lena", Email: "lena@example.org"})
	ask(w.Device(), "Lena")
	w.Exec("UPDATE people SET active = 0 WHERE id = ?", lena.ID)
	confirmReset(w.Device(), w.LastLink("reset-pin")).Want(400, "reset_link_invalid")
	if w.Person("Lena").PinHash != lena.PinHash {
		t.Error("a new PIN")
	}
}

// statuses are the answers to the same request, made by so many at the same moment.
func statuses(count int, call func() *apitest.Response) []int {
	found := make([]int, count)
	start := make(chan struct{})
	var all sync.WaitGroup
	for i := range found {
		all.Go(func() {
			<-start
			found[i] = call().Status
		})
	}
	close(start)
	all.Wait()
	slices.Sort(found)
	return found
}

// Security review 2026-10-30, a deferred minor
// 4. A reset link works once even when it is used twice at the same moment; the hourly limit holds the same way
func TestALinkWorksOnceEvenAtTheSameMoment(t *testing.T) {
	w := withMails(t)
	for range 3 {
		ask(w.Device(), "Admin")
		token := w.LastLink("reset-pin")
		got := statuses(4, func() *apitest.Response { return confirmReset(w.Device(), token) })
		if !slices.Equal(got, []int{200, 400, 400, 400}) {
			t.Errorf("answered %v", got)
		}
	}
}

// Security review 2026-10-30, a deferred minor
func TestThreeMailsPerHourAtTheSameMoment(t *testing.T) {
	w := withMails(t)
	statuses(6, func() *apitest.Response { return ask(w.Device(), "Admin") })
	if got := w.Mails(); len(got) != 3 {
		t.Errorf("%d mails", len(got))
	}
}

// Security review 2026-10-30, a deferred minor
// 5. The answer doesn't wait for the mail: how long it takes would tell who has an address
func TestAnswerDoesntWaitForTheMail(t *testing.T) {
	w := withMails(t)
	release := make(chan struct{})
	w.Mailer.Send = func(mail mailer.Mail) error {
		<-release
		return w.TakeMail(mail)
	}
	answered := make(chan *apitest.Response, 1)
	go func() { answered <- ask(w.Device(), "Admin") }()
	select {
	case got := <-answered:
		got.Want(http.StatusOK, "")
	case <-time.After(5 * time.Second):
		t.Error("the answer waits for the mail")
	}
	close(release)
	if got := recipients(w.Mails()); !reflect.DeepEqual(got, []string{"admin@example.org"}) {
		t.Errorf("mails to %q", got)
	}
}

// Hub hardening 2026-12-17, point 3: two open links of one person, used at the same moment, can't both set a PIN. Using
// one ends the others in the same transaction as the new PIN, so the second gets the answer of a used link. Real
// requests in two goroutines on the hub's one connection (_txlock=immediate); go test -race.
func TestTwoLinksOfOnePersonAtTheSameMoment(t *testing.T) {
	w := withMails(t)
	for round := range 10 {
		// Old links don't count towards the next round's limit per hour
		w.Exec("DELETE FROM pin_resets")
		ask(w.Device(), "Admin")
		ask(w.Device(), "Admin")
		mails := w.Mails()
		tokens := []string{
			apitest.LinkToken(t, "reset-pin", mails[len(mails)-2].Text), apitest.LinkToken(t, "reset-pin", mails[len(mails)-1].Text),
		}
		// Each link with a PIN of its own, to tell whose was stored
		type use struct{ token, pin string }
		which := make(chan use, 2)
		which <- use{tokens[0], "1111"}
		which <- use{tokens[1], "2222"}
		var mu sync.Mutex
		answers := map[string]*apitest.Response{}
		got := statuses(2, func() *apitest.Response {
			u := <-which
			answer := w.Device().Call("POST", "/api/pin-reset/confirm", map[string]string{"token": u.token, "pin": u.pin})
			mu.Lock()
			answers[u.pin] = answer
			mu.Unlock()
			return answer
		})
		if !slices.Equal(got, []int{200, 400}) {
			t.Errorf("round %d: answered %v", round, got)
			continue
		}
		winner, loser := "1111", "2222"
		if answers[winner].Status != 200 {
			winner, loser = loser, winner
		}
		answers[loser].Want(400, "reset_link_invalid")
		stored := w.Person(apitest.Admin).PinHash
		if bcrypt.CompareHashAndPassword([]byte(stored), []byte(winner)) != nil {
			t.Errorf("round %d: the stored PIN isn't the winner's %s", round, winner)
		}
		var open int
		if err := w.DB.QueryRow("SELECT count(*) FROM pin_resets WHERE used_at IS NULL").Scan(&open); err != nil || open != 0 {
			t.Errorf("round %d: %d links still open (%v)", round, open, err)
		}
	}
}
