package links_test

import (
	"context"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/frankandreas/family-hub/backend/internal/apitest"
	"github.com/frankandreas/family-hub/backend/internal/db"
	"github.com/frankandreas/family-hub/backend/internal/db/q"
	"github.com/frankandreas/family-hub/backend/internal/links"
)

const hub = "https://home.local.example.ch"

var kinds = map[string]links.Kind{"reset-pin": links.PINReset, "confirm-email": links.EmailConfirm}

func create(t *testing.T, w *apitest.World, l *links.Links, k links.Kind, personID int64, email string) (url string) {
	t.Helper()
	err := db.InTx(t.Context(), w.DB, func(tx *q.Queries) (err error) {
		url, err = l.Create(t.Context(), tx, k, personID, email)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return url
}

func TestALinkWorksOnceUntilItExpires(t *testing.T) {
	w := apitest.New(t, nil)
	l := links.New(w.DB, hub, w.Now)
	start := time.Now()
	for page, lifetime := range map[string]time.Duration{"reset-pin": 30 * time.Minute, "confirm-email": 24 * time.Hour} {
		k := kinds[page]
		w.SetNow(start)
		token := apitest.LinkToken(t, page, create(t, w, l, k, 1, "admin@example.org"))
		late := apitest.LinkToken(t, page, create(t, w, l, k, 1, "admin@example.org"))
		w.SetNow(start.Add(lifetime))
		// A link of the other kind is none
		if _, ok, err := l.Claim(t.Context(), 1-k, token); ok || err != nil {
			t.Errorf("%s as the other kind: %v %v", page, ok, err)
		}
		got, ok, err := l.Claim(t.Context(), k, token)
		want := links.Claimed{PersonID: 1}
		if k == links.EmailConfirm {
			want.Email = "admin@example.org"
		}
		if got != want || !ok || err != nil {
			t.Errorf("%s: %v %v %v, want %v", page, got, ok, err, want)
		}
		if _, ok, err := l.Claim(t.Context(), k, token); ok || err != nil {
			t.Errorf("%s again: %v %v", page, ok, err)
		}
		if open, err := l.HasOpen(t.Context(), k, 1); !open || err != nil {
			t.Errorf("%s: open %v %v, want the second one", page, open, err)
		}
		w.SetNow(start.Add(lifetime + time.Microsecond))
		if open, err := l.HasOpen(t.Context(), k, 1); open || err != nil {
			t.Errorf("%s: open %v %v after it expired", page, open, err)
		}
		if _, ok, err := l.Claim(t.Context(), k, late); ok || err != nil {
			t.Errorf("%s after it expired: %v %v", page, ok, err)
		}
		if _, ok, err := l.Claim(t.Context(), k, "nonsense"); ok || err != nil {
			t.Errorf("%s: an unknown one: %v %v", page, ok, err)
		}
	}
}

// Without the hub's address a link is its path; the database never has its token.
func TestOnlyTheHashIsKept(t *testing.T) {
	w := apitest.New(t, nil)
	url := create(t, w, links.New(w.DB, "", w.Now), links.PINReset, 1, "")
	token, ok := strings.CutPrefix(url, "/reset-pin#token=")
	if !ok || len(token) != 43 {
		t.Errorf("%q, want the path with 32 random bytes", url)
	}
	var kept string
	if err := w.DB.QueryRow("SELECT token_hash FROM pin_resets").Scan(&kept); err != nil {
		t.Fatal(err)
	}
	if len(kept) != 64 || strings.Contains(kept, token) {
		t.Errorf("kept %q", kept)
	}
}

func TestEndOpenEndsOnlyThePersonsLinksOfTheKind(t *testing.T) {
	w := apitest.New(t, nil)
	lena := w.AddPerson(apitest.Person{Name: "Lena"})
	l := links.New(w.DB, hub, w.Now)
	for _, k := range kinds {
		create(t, w, l, k, 1, "admin@example.org")
		create(t, w, l, k, lena.ID, "lena@example.org")
	}
	if err := l.EndOpen(t.Context(), q.New(w.DB), links.PINReset, 1); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		k      links.Kind
		person int64
		open   bool
	}{{links.PINReset, 1, false}, {links.PINReset, lena.ID, true}, {links.EmailConfirm, 1, true}, {links.EmailConfirm, lena.ID, true}} {
		if open, err := l.HasOpen(t.Context(), c.k, c.person); open != c.open || err != nil {
			t.Errorf("kind %d of person %d: open %v %v, want %v", c.k, c.person, open, err, c.open)
		}
	}
}

// Three an hour for each person and kind, used or not, also when asked for at the same moment (security review
// 2026-10-30, a deferred minor).
func TestThreePerHourAtTheSameMoment(t *testing.T) {
	w := apitest.New(t, nil)
	lena := w.AddPerson(apitest.Person{Name: "Lena"})
	start := time.Now()
	l := links.New(w.DB, hub, w.Now)
	many := func(k links.Kind, person int64) (made int) {
		var mu sync.Mutex
		var all sync.WaitGroup
		for range 10 {
			all.Go(func() {
				var url string
				var ok bool
				err := db.InTx(context.Background(), w.DB, func(tx *q.Queries) (err error) {
					url, ok, err = l.CreateLimited(context.Background(), tx, k, person, "a@example.org")
					return err
				})
				if err != nil || ok != (url != "") {
					t.Errorf("%q %v %v", url, ok, err)
				}
				mu.Lock()
				defer mu.Unlock()
				if ok {
					made++
				}
			})
		}
		all.Wait()
		return made
	}
	for _, c := range []struct {
		after  time.Duration
		k      links.Kind
		person int64
		want   int
	}{
		{0, links.PINReset, 1, 3},
		{0, links.PINReset, lena.ID, 3},
		{0, links.EmailConfirm, 1, 3},
		{time.Hour - time.Microsecond, links.PINReset, 1, 0},
		{time.Hour, links.PINReset, 1, 3},
	} {
		w.SetNow(start.Add(c.after))
		if made := many(c.k, c.person); made != c.want {
			t.Errorf("after %s, kind %d for %d: %d links, want %d", c.after, c.k, c.person, made, c.want)
		}
	}
}

// Privacy review 2026-11-07: an hour after they expired, links are deleted; an address confirmation holds the address
// it went to, which mustn't stay for years. A link still counting towards the limit per hour stays.
func TestExpiredLinksAreDropped(t *testing.T) {
	w := apitest.New(t, nil)
	lena := w.AddPerson(apitest.Person{Name: "Lena", Email: "lena@example.ch"})
	now := time.Now().UTC().Truncate(time.Microsecond)
	w.SetNow(now)
	at := func(ago time.Duration) db.Time { return db.Time{Time: now.Add(-ago)} }
	for i, ago := range []time.Duration{400 * 24 * time.Hour, 80 * time.Minute, 10 * time.Minute} {
		w.Exec(`INSERT INTO email_confirms (person_id, email, token_hash, created_at, expires_at)
			VALUES (?, 'old@example.ch', ?, ?, ?)`, lena.ID, strings.Repeat(string(rune('a'+i)), 64), at(ago),
			at(ago-30*time.Minute))
	}
	w.Exec("INSERT INTO pin_resets (person_id, token_hash, created_at, expires_at) VALUES (?, ?, ?, ?)",
		lena.ID, strings.Repeat("f", 64), at(0), at(2*time.Hour))
	create(t, w, links.New(w.DB, hub, w.Now), links.PINReset, lena.ID, "")
	rows, err := w.DB.Query("SELECT created_at FROM email_confirms ORDER BY created_at")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var kept []time.Time
	for rows.Next() {
		var created db.Time
		if err := rows.Scan(&created); err != nil {
			t.Fatal(err)
		}
		kept = append(kept, created.Time)
	}
	if want := []time.Time{now.Add(-80 * time.Minute), now.Add(-10 * time.Minute)}; !reflect.DeepEqual(kept, want) {
		t.Errorf("kept %v, want %v", kept, want)
	}
	var resets int
	if err := w.DB.QueryRow("SELECT count(*) FROM pin_resets").Scan(&resets); err != nil || resets != 1 {
		t.Errorf("%d PIN resets (%v), want the new one", resets, err)
	}
}
