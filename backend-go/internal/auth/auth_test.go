package auth_test

import (
	"net/http"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"

	"github.com/frankandreas/family-hub/backend/internal/apitest"
	"github.com/frankandreas/family-hub/backend/internal/auth"
)

func wantLogin(t *testing.T, w *apitest.World, what, token string, want bool) {
	t.Helper()
	if p, ok, err := w.Auth.PersonForToken(t.Context(), token); ok != want || (p.ID != 0) != want || err != nil {
		t.Errorf("%s: %q %v %v, want %v", what, p.Name, ok, err, want)
	}
}

// What a valid signature doesn't settle: whether the person is still there, active and not logged out.
func TestALoginCountsOnlyForAnActivePersonWithThisVersion(t *testing.T) {
	w := apitest.New(t, nil)
	w.AddPerson(apitest.Person{Name: "Lena"})
	w.Login("Lena")
	token := w.Cookie(auth.SessionCookie)
	lena, ok, err := w.Auth.PersonForToken(t.Context(), token)
	if !ok || lena.Name != "Lena" || err != nil {
		t.Fatalf("%q %v %v", lena.Name, ok, err)
	}
	wantLogin(t, w, "no token", "", false)
	w.Exec("UPDATE people SET active = 0 WHERE id = ?", lena.ID)
	wantLogin(t, w, "inactive", token, false)
	w.Exec("UPDATE people SET active = 1, token_version = token_version + 1 WHERE id = ?", lena.ID)
	wantLogin(t, w, "logged out everywhere", token, false)
	w.Exec("UPDATE people SET token_version = token_version - 1 WHERE id = ?", lena.ID)
	wantLogin(t, w, "as before", token, true)
	w.Exec("DELETE FROM people WHERE id = ?", lena.ID)
	wantLogin(t, w, "gone", token, false)
	nobody := signed(t, w.Key, changed(sessionClaims, jwt.MapClaims{"sub": "Admin", "exp": w.Now().Unix() + 300}))
	wantLogin(t, w, "no number", nobody, false)
}

// The rest of test_one_kind_of_token_never_counts_as_the_other
func TestAManageTokenWithAMadeUpIDIsNoLogin(t *testing.T) {
	w := apitest.New(t, nil)
	admin := jwt.MapClaims{"sub": "1", "ver": 0, "jti": "x", "exp": w.Now().Unix() + 300}
	wantLogin(t, w, "session", signed(t, w.Key, changed(sessionClaims, admin)), true)
	wantLogin(t, w, "manage", signed(t, w.Key, changed(manageClaims, admin)), false)
}

func TestLogOutEndsThisLoginOnly(t *testing.T) {
	w := apitest.New(t, nil)
	other := w.Device()
	w.Login(apitest.Admin)
	other.Login(apitest.Admin)
	token := w.Cookie(auth.SessionCookie)
	// The second time changes nothing, nor does what is no login
	for _, ended := range []string{token, token, w.Cookie(auth.ManageCookie), "", "nonsense"} {
		if err := w.Auth.EndLogin(t.Context(), ended); err != nil {
			t.Fatal(err)
		}
	}
	wantLogin(t, w, "the ended login", token, false)
	wantLogin(t, w, "another login", other.Cookie(auth.SessionCookie), true)
	var rows int
	if err := w.DB.QueryRow("SELECT count(*) FROM ended_logins").Scan(&rows); err != nil || rows != 1 {
		t.Errorf("%d ended logins, %v; want 1", rows, err)
	}
}

// An ended login is kept until its token runs out: not shorter, or it would count again.
func TestEndedLoginsAreKeptUntilTheyExpire(t *testing.T) {
	w := apitest.New(t, nil)
	w.SetNow(noon)
	w.Login(apitest.Admin)
	if err := w.Auth.EndLogin(t.Context(), w.Cookie(auth.SessionCookie)); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		after time.Duration
		rows  int
	}{{auth.TokenLifetime, 1}, {auth.TokenLifetime + time.Second, 0}} {
		w.SetNow(noon.Add(c.after))
		if err := w.Auth.EndLogin(t.Context(), ""); err != nil {
			t.Fatal(err)
		}
		var rows int
		if err := w.DB.QueryRow("SELECT count(*) FROM ended_logins").Scan(&rows); err != nil || rows != c.rows {
			t.Errorf("after %s: %d rows, %v; want %d", c.after, rows, err, c.rows)
		}
	}
}

// Cloudflare may set the header without a value; a page can't take it away.
func TestOutside(t *testing.T) {
	for _, c := range []struct {
		header http.Header
		want   bool
	}{
		{http.Header{}, false},
		{http.Header{"Cf-Access-Jwt-Assertion": {"x"}, "X-Forwarded-For": {"203.0.113.7"}}, false},
		{http.Header{"Cf-Connecting-Ip": {"203.0.113.7"}}, true},
		{http.Header{"Cf-Connecting-Ip": {""}}, true},
	} {
		if got := auth.Outside(&http.Request{Header: c.header}); got != c.want {
			t.Errorf("%v: %v", c.header, got)
		}
	}
}

// Nobody is let in, but nobody is told that their login is over either.
func TestAnUnreadableDatabaseIsAnError(t *testing.T) {
	w := apitest.New(t, nil)
	w.Login(apitest.Admin)
	w.Exec("DROP TABLE ended_logins")
	if p, ok, err := w.Auth.PersonForToken(t.Context(), w.Cookie(auth.SessionCookie)); ok || p.ID != 0 || err == nil {
		t.Errorf("%q %v %v, want only an error", p.Name, ok, err)
	}
	// A token that is none needs no database
	wantLogin(t, w, "nonsense", "nonsense", false)
}
