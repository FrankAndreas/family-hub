package auth_test

import (
	"net/http"
	"slices"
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

const day = 24 * time.Hour

func endLogin(t *testing.T, w *apitest.World, token string) {
	t.Helper()
	if err := w.Auth.EndLogin(t.Context(), token); err != nil {
		t.Fatal(err)
	}
}

// renewedLogin logs in at noon and renews the login on day 2, when the hub's clock stays.
func renewedLogin(t *testing.T, w *apitest.World) (old, renewed string) {
	t.Helper()
	w.SetNow(noon)
	w.Login(apitest.Admin)
	old = w.Cookie(auth.SessionCookie)
	w.SetNow(noon.Add(2 * day))
	w.Get("/api/me").Want(200, "")
	if renewed = w.Cookie(auth.SessionCookie); renewed == old {
		t.Fatal("not renewed")
	}
	return old, renewed
}

// wantEndedForGood lets the time pass until the renewed copy, which runs out on day 32, has done so. All the while
// others log out, which cleans up.
func wantEndedForGood(t *testing.T, w *apitest.World, renewed string) {
	t.Helper()
	for _, after := range []time.Duration{3 * day, 30*day + time.Second, 31 * day, 32*day - time.Second, 32 * day} {
		w.SetNow(noon.Add(after))
		other := w.Device()
		other.Login(apitest.Admin)
		endLogin(t, w, other.Cookie(auth.SessionCookie))
		wantLogin(t, w, "the renewed copy after "+after.String(), renewed, false)
	}
}

// A browser may log out with an older copy of its login: the renewed ones run out later, and must stay ended until then.
func TestLogOutWithAnOlderCopyEndsTheRenewedOneForGood(t *testing.T) {
	w := apitest.New(t, nil)
	old, renewed := renewedLogin(t, w)
	endLogin(t, w, old)
	wantEndedForGood(t, w, renewed)
}

func TestLoggingOutTwiceEndsTheRenewedCopyForGood(t *testing.T) {
	for name, newerFirst := range map[string]bool{"the older copy first": false, "the newer copy first": true} {
		t.Run(name, func(t *testing.T) {
			w := apitest.New(t, nil)
			first, second := renewedLogin(t, w)
			renewed := second
			if newerFirst {
				first, second = second, first
			}
			endLogin(t, w, first)
			endLogin(t, w, second)
			wantEndedForGood(t, w, renewed)
		})
	}
}

// The Python backend kept an ended login only as long as the copy it was ended with.
func TestASecondLogOutExtendsPythonsRow(t *testing.T) {
	w := apitest.New(t, nil)
	_, renewed := renewedLogin(t, w)
	login, _ := auth.NewTokens(w.Key, w.Now).Claims(renewed, auth.TypeSession)
	w.Exec("INSERT INTO ended_logins (jti, expires_at) VALUES (?, '2027-01-15 12:00:00.000000')", login.JTI)
	endLogin(t, w, renewed)
	wantEndedForGood(t, w, renewed)
}

func endedUntil(t *testing.T, w *apitest.World) (found []string) {
	t.Helper()
	rows, err := w.DB.Query("SELECT CAST(expires_at AS TEXT) FROM ended_logins")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var until string
		if err := rows.Scan(&until); err != nil {
			t.Fatal(err)
		}
		found = append(found, until)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return found
}

func TestALaterExpiryIsKept(t *testing.T) {
	w := apitest.New(t, nil)
	_, renewed := renewedLogin(t, w)
	login, _ := auth.NewTokens(w.Key, w.Now).Claims(renewed, auth.TypeSession)
	const later = "2027-06-01 12:00:00.000000"
	w.Exec("INSERT INTO ended_logins (jti, expires_at) VALUES (?, ?)", login.JTI, later)
	endLogin(t, w, renewed)
	if got := endedUntil(t, w); !slices.Equal(got, []string{later}) {
		t.Errorf("ended until %q, want %q", got, later)
	}
}

// An ended login is kept as long as a copy of it can count: a token's lifetime from the logout, and an hour for a
// renewal that was running then. After that it is cleaned up.
func TestEndedLoginsAreKeptUntilEveryCopyHasExpired(t *testing.T) {
	w := apitest.New(t, nil)
	w.SetNow(noon)
	w.Login(apitest.Admin)
	endLogin(t, w, w.Cookie(auth.SessionCookie))
	for _, c := range []struct {
		after time.Duration
		rows  int
	}{{auth.TokenLifetime + time.Hour, 1}, {auth.TokenLifetime + time.Hour + time.Second, 0}} {
		w.SetNow(noon.Add(c.after))
		endLogin(t, w, "")
		if got := endedUntil(t, w); len(got) != c.rows {
			t.Errorf("after %s: %q, want %d rows", c.after, got, c.rows)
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
