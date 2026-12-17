package pins_test

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/crypto/bcrypt"

	"github.com/frankandreas/family-hub/backend/internal/apitest"
	"github.com/frankandreas/family-hub/backend/internal/auth"
	"github.com/frankandreas/family-hub/backend/internal/db"
	"github.com/frankandreas/family-hub/backend/internal/db/q"
	"github.com/frankandreas/family-hub/backend/internal/pins"
)

// Wrong PINs lock the person: 5 in a row for 15 minutes, doubling. A browser the person logged in with before isn't
// locked by other devices' wrong PINs. A comment above a test names the review it came from, if any.

func TestHashPIN(t *testing.T) {
	hash, err := pins.HashPIN("1234", 5)
	if err != nil {
		t.Fatal(err)
	}
	if cost, err := bcrypt.Cost([]byte(hash)); err != nil || cost != 5 {
		t.Errorf("cost %d, %v", cost, err)
	}
	if err := bcrypt.CompareHashAndPassword([]byte(hash), []byte("1234")); err != nil {
		t.Error(err)
	}
	if again, _ := pins.HashPIN("1234", 5); again == hash {
		t.Error("one PIN gives the same hash twice")
	}
}

// wrongPINs uses up the tries of the Admin on this device.
func wrongPINs(t *testing.T, d *apitest.Device) {
	t.Helper()
	for range pins.MaxFailedLogins {
		d.TryLogin(apitest.Admin, "0000").Want(401, "wrong_name_or_pin")
	}
}

func wantLocked(t *testing.T, got *apitest.Response, minutes int) {
	t.Helper()
	detail, _ := got.Detail().(map[string]any)
	if got.Status != 429 || len(detail) != 2 || detail["code"] != "locked" || detail["minutes"] != float64(minutes) {
		t.Errorf("%d %s, want locked for %d minutes", got.Status, got.Body, minutes)
	}
	if got.Header["Set-Cookie"] != nil {
		t.Errorf("cookies %q", got.Header["Set-Cookie"])
	}
}

// wantTries checks what is counted against the Admin.
func wantTries(t *testing.T, w *apitest.World, failed, lockouts int64) {
	t.Helper()
	if p := w.Person(apitest.Admin); p.FailedLogins != failed || p.Lockouts != lockouts {
		t.Errorf("%d wrong PINs and %d locks, want %d and %d", p.FailedLogins, p.Lockouts, failed, lockouts)
	}
}

func count(t *testing.T, w *apitest.World, query string, args ...any) (n int) {
	t.Helper()
	if err := w.DB.QueryRow(query, args...).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestWrongPINAndLockout(t *testing.T) {
	w := apitest.New(t, nil)
	for range 4 {
		w.TryLogin("admin", "0000").Want(401, "wrong_name_or_pin")
	}
	w.TryLogin("Admin", "0000").Want(401, "wrong_name_or_pin")
	// Locked now, even with the right PIN
	wantLocked(t, w.TryLogin("Admin", apitest.AdminPIN), 15)
}

func TestEachLockInARowIsTwiceAsLong(t *testing.T) {
	w := apitest.New(t, nil)
	now := time.Date(2026, 12, 16, 12, 0, 0, 123456789, time.UTC)
	w.SetNow(now)
	for i, minutes := range []int{15, 30, 60, 120, 240, 480, 960, 1440, 1440} {
		wrongPINs(t, w.Device())
		wantTries(t, w, 0, int64(i+1))
		wantLocked(t, w.TryLogin(apitest.Admin, apitest.AdminPIN), minutes)
		// A minute that has begun counts
		w.SetNow(now.Add(time.Duration(minutes-1)*time.Minute + time.Second))
		wantLocked(t, w.TryLogin(apitest.Admin, apitest.AdminPIN), 1)
		now = now.Add(time.Duration(minutes) * time.Minute)
		w.SetNow(now)
	}
	// Over; and a correct PIN starts again from the first
	w.Login(apitest.Admin)
	wantTries(t, w, 0, 0)
	if w.Person(apitest.Admin).LockedUntil.Valid {
		t.Error("still locked")
	}
	other := w.Device()
	wrongPINs(t, other)
	wantLocked(t, other.TryLogin(apitest.Admin, apitest.AdminPIN), 15)
}

// Security review 2026-10-29
func TestParallelWrongPINsCountEveryTry(t *testing.T) {
	// Many guesses at once: each one counts, so no more than the allowed few get an answer before the lock
	w := apitest.New(t, nil)
	verify := w.Pins.Verify
	w.Pins.Verify = func(pin, hash string) bool {
		time.Sleep(50 * time.Millisecond)
		return verify(pin, hash)
	}
	var wg sync.WaitGroup
	codes := make([]int, 20)
	for i := range codes {
		wg.Go(func() { codes[i] = w.Device().TryLogin(apitest.Admin, fmt.Sprint(2000+i)).Status })
	}
	wg.Wait()
	slices.Sort(codes)
	want := slices.Concat(slices.Repeat([]int{401}, 5), slices.Repeat([]int{429}, 15))
	if !slices.Equal(codes, want) {
		t.Errorf("%v, want 5 tries", codes)
	}
}

// Security review 2026-10-29
func TestOwnPINChangeCountsWrongOldPINs(t *testing.T) {
	w := apitest.New(t, nil)
	w.Login(apitest.Admin)
	for range pins.MaxFailedLogins {
		w.Call("PUT", "/api/me/pin", map[string]string{"old_pin": "0000", "pin": "1357"}).Want(401, "wrong_pin")
	}
	wantLocked(t, w.Call("PUT", "/api/me/pin", map[string]string{"old_pin": apitest.AdminPIN, "pin": "1357"}), 15)
}

// Known devices. Security review 2026-10-30, finding 1: anyone at home could lock every parent out with wrong PINs

func TestWrongPINsElsewhereDontLockAKnownDevice(t *testing.T) {
	w := apitest.New(t, nil)
	w.Login(apitest.Admin)
	w.Call("POST", "/api/logout", nil).Want(200, "")
	other := w.Device()
	wrongPINs(t, other)
	wantLocked(t, other.TryLogin(apitest.Admin, apitest.AdminPIN), 15)
	w.Login(apitest.Admin)
}

func TestAKnownDeviceGetsAFewTriesOfItsOwn(t *testing.T) {
	w := apitest.New(t, nil)
	known := w.Device()
	known.Login(apitest.Admin)
	known.Call("POST", "/api/logout", nil).Want(200, "")
	wrongPINs(t, known)
	// Its wrong PINs didn't count against the person
	wantTries(t, w, 0, 0)
	w.Device().Login(apitest.Admin)
	// Now it is a device like any other: its wrong PINs count, and lock the person
	wrongPINs(t, known)
	wantLocked(t, known.TryLogin(apitest.Admin, apitest.AdminPIN), 15)
}

func TestACorrectPINGivesAKnownDeviceItsTriesBack(t *testing.T) {
	w := apitest.New(t, nil)
	w.Login(apitest.Admin)
	for range 2 {
		for range pins.MaxFailedLogins - 1 {
			w.TryLogin(apitest.Admin, "0000").Want(401, "wrong_name_or_pin")
		}
		w.Login(apitest.Admin)
	}
	if n := count(t, w, "SELECT count(*) FROM known_devices WHERE failed_logins = 0"); n != 1 {
		t.Errorf("%d known devices without wrong PINs, want 1", n)
	}
}

func TestADeviceIsKnownPerPerson(t *testing.T) {
	w := apitest.New(t, nil)
	w.AddPerson(apitest.Person{Name: "Lena"})
	tablet := w.Device()
	tablet.Login("Lena")
	tablet.Call("POST", "/api/logout", nil).Want(200, "")
	wrongPINs(t, w.Device())
	wantLocked(t, tablet.TryLogin(apitest.Admin, apitest.AdminPIN), 15)
}

func TestACorrectLoginOnAKnownDeviceLiftsTheLock(t *testing.T) {
	w := apitest.New(t, nil)
	w.Login(apitest.Admin)
	w.Call("POST", "/api/logout", nil).Want(200, "")
	wrongPINs(t, w.Device())
	w.Login(apitest.Admin)
	w.Device().Login(apitest.Admin)
}

func TestTheDeviceCookieStaysWithTheHub(t *testing.T) {
	w := apitest.New(t, map[string]string{"COOKIE_DOMAIN": "local.example.ch"})
	header := w.Login(apitest.Admin).SetCookie(auth.DeviceCookie)
	// Other apps at home get the login cookie, never this one
	if strings.Contains(header, "Domain=") || !strings.Contains(header, "HttpOnly") ||
		!strings.Contains(header, "SameSite=Strict") || !strings.Contains(header, "Path=/api") {
		t.Error(header)
	}
}

// Over https the device cookie is __Host-hub_device, which another app on the family's domain can't set. A browser
// known under the old name stays known: the hub takes the old cookie once, if it is a browser the person logged in with,
// and moves it to the new name.
func TestAKnownBrowserMovesToTheNewName(t *testing.T) {
	w := apitest.New(t, map[string]string{"COOKIE_DOMAIN": "local.example.ch", "COOKIE_INSECURE": ""})
	w.Login(apitest.Admin)
	secret := w.Cookie("__Host-hub_device")
	if len(secret) != 43 {
		t.Fatalf("secret %q, want a __Host- cookie", secret)
	}
	w.SetCookie("__Host-hub_device", "")
	w.SetCookie(auth.DeviceCookie, secret)
	wrongPINs(t, w.Device())
	got := w.Login(apitest.Admin)
	if moved := got.Cookies()["__Host-hub_device"]; moved == nil || moved.Value != secret || moved.Path != "/" {
		t.Errorf("%v, want the secret under the new name", moved)
	}
	if old := got.Cookies()[auth.DeviceCookie]; old == nil || old.MaxAge >= 0 {
		t.Errorf("%v, want the old name deleted", old)
	}
}

// A browser several people logged in with (the family's iPad) has one secret for all of them: moved for the first who
// logs in after the update, it stays known for the others too. Is the first somebody who never logged in there, the
// browser gets a new secret, and is known to the others again at their next login.
func TestASharedBrowserMovesForEveryone(t *testing.T) {
	for _, first := range []string{apitest.Admin, "Mia"} {
		w := apitest.New(t, map[string]string{"COOKIE_DOMAIN": "local.example.ch", "COOKIE_INSECURE": ""})
		w.AddPerson(apitest.Person{Name: "Lena"})
		w.AddPerson(apitest.Person{Name: "Mia"})
		w.Login(apitest.Admin)
		w.Login("Lena")
		secret := w.Cookie("__Host-hub_device")
		w.SetCookie("__Host-hub_device", "")
		w.SetCookie(auth.DeviceCookie, secret)
		w.Login(first)
		wrongPINs(t, w.Device())
		got := w.TryLogin(apitest.Admin, apitest.AdminPIN)
		if moved := w.Cookie("__Host-hub_device") == secret; moved != (first == apitest.Admin) {
			t.Errorf("first %s: secret kept %v", first, moved)
		}
		if first == apitest.Admin {
			got.Want(200, "")
			// Lena too
			for range pins.MaxFailedLogins {
				w.Device().TryLogin("Lena", "0000")
			}
			w.Login("Lena")
		} else {
			wantLocked(t, got, 15)
		}
	}
}

// A secret under the old name that the person's browser never had (another app at home may have planted it, to know
// a browser's secret and get past the lock) is never taken.
func TestAnUnknownOldDeviceCookieIsNotTaken(t *testing.T) {
	w := apitest.New(t, map[string]string{"COOKIE_DOMAIN": "local.example.ch", "COOKIE_INSECURE": ""})
	planted := strings.Repeat("p", 43)
	w.SetCookie(auth.DeviceCookie, planted)
	got := w.Login(apitest.Admin)
	if c := got.Cookies()["__Host-hub_device"]; c == nil || c.Value == planted || len(c.Value) != 43 {
		t.Errorf("%v, want a new secret", c)
	}
	// Nor does a planted one get past the lock
	wrongPINs(t, w.Device())
	other := w.Device()
	other.SetCookie(auth.DeviceCookie, planted)
	wantLocked(t, other.TryLogin(apitest.Admin, apitest.AdminPIN), 15)
}

func TestKnownDevicesAreCapped(t *testing.T) {
	w := apitest.New(t, nil)
	first := w.Device()
	first.Login(apitest.Admin)
	last := w.Device()
	for range pins.MaxDevices + 4 {
		last = w.Device()
		last.Login(apitest.Admin)
	}
	if n := count(t, w, "SELECT count(*) FROM known_devices"); n != pins.MaxDevices {
		t.Errorf("%d known devices, want %d", n, pins.MaxDevices)
	}
	// The oldest is forgotten, the newest isn't; another person's don't count
	w.AddPerson(apitest.Person{Name: "Lena"})
	w.Device().Login("Lena")
	wrongPINs(t, w.Device())
	wantLocked(t, first.TryLogin(apitest.Admin, apitest.AdminPIN), 15)
	last.Login(apitest.Admin)
	if n := count(t, w, "SELECT count(*) FROM known_devices"); n != pins.MaxDevices+1 {
		t.Errorf("%d known devices, want Lena's too", n)
	}
}

func TestABrowserKeepsItsSecret(t *testing.T) {
	w := apitest.New(t, nil)
	w.AddPerson(apitest.Person{Name: "Lena"})
	w.Login(apitest.Admin)
	secret := w.Cookie(auth.DeviceCookie)
	if len(secret) != 43 {
		t.Errorf("a secret of %d characters, want 32 random bytes", len(secret))
	}
	// One cookie for everyone who logs in with it
	w.Login("Lena")
	if got := w.Cookie(auth.DeviceCookie); got != secret {
		t.Error("the second person got the browser a new secret")
	}
	if n := count(t, w, "SELECT count(*) FROM known_devices WHERE length(secret_hash) = 64"); n != 2 {
		t.Errorf("%d known devices, want 2", n)
	}
}

// net/http leaves characters out of a cookie it sets: the browser would come back with another secret each time.
func TestASecretNoCookieCanCarryIsReplaced(t *testing.T) {
	w := apitest.New(t, nil)
	admin := w.Person(apitest.Admin)
	if _, err := w.Pins.RememberDevice(t.Context(), admin.ID, "a;b"); err != nil {
		t.Fatal(err)
	}
	bad := apitest.Headers{"Cookie": auth.DeviceCookie + `="a\073b"`}
	body := map[string]string{"name": apitest.Admin, "pin": apitest.AdminPIN}
	// Unknown, although it was stored once
	wrongPINs(t, w.Device())
	wantLocked(t, w.Call("POST", "/api/login", body, bad), 15)
	w.Exec("UPDATE people SET locked_until = NULL")
	got := w.Call("POST", "/api/login", body, bad)
	got.Want(200, "")
	if secret := got.Cookies()[auth.DeviceCookie]; secret == nil || len(secret.Value) != 43 {
		t.Fatalf("%v, want a new secret", secret)
	}
	wrongPINs(t, w.Device())
	w.Login(apitest.Admin)
}

// During the check

// heldCheck makes every check of a PIN wait: started tells that one has begun, release lets all go on.
func heldCheck(t *testing.T, w *apitest.World) (started <-chan struct{}, release func()) {
	t.Helper()
	verify, begun, held := w.Pins.Verify, make(chan struct{}, 100), make(chan struct{})
	w.Pins.Verify = func(pin, hash string) bool {
		begun <- struct{}{}
		<-held
		return verify(pin, hash)
	}
	release = sync.OnceFunc(func() { close(held) })
	t.Cleanup(release)
	return begun, release
}

func TestAPINChangedDuringTheCheckMakesItFail(t *testing.T) {
	for _, pin := range []string{apitest.AdminPIN, "0000"} {
		w := apitest.New(t, nil)
		w.Device().TryLogin(apitest.Admin, "0000").Want(401, "wrong_name_or_pin")
		verify, hash := w.Pins.Verify, ""
		w.Pins.Verify = func(pin, stored string) bool {
			// On the one connection: the check must not hold it
			var err error
			if hash, err = w.Pins.Hash("2468"); err != nil {
				t.Error(err)
			}
			if err := db.InTx(t.Context(), w.DB, func(tx *q.Queries) error {
				return pins.SetNew(t.Context(), tx, 1, hash)
			}); err != nil {
				t.Error(err)
			}
			w.Exec("UPDATE people SET failed_logins = 3, lockouts = 2")
			return verify(pin, stored)
		}
		got := w.TryLogin(apitest.Admin, pin)
		if got.Want(401, "wrong_name_or_pin"); got.Header["Set-Cookie"] != nil {
			t.Errorf("cookies %q", got.Header["Set-Cookie"])
		}
		wantTries(t, w, 3, 2)
		if p := w.Person(apitest.Admin); p.PinHash != hash || p.TokenVersion != 1 {
			t.Errorf("version %d, want the new PIN", p.TokenVersion)
		}
		if n := count(t, w, "SELECT count(*) FROM known_devices"); n != 0 {
			t.Errorf("%d known devices", n)
		}
	}
}

func TestLoginsDontHoldUpSessions(t *testing.T) {
	w := apitest.New(t, nil)
	other := w.Device()
	other.Login(apitest.Admin)
	started, release := heldCheck(t, w)
	login := make(chan *apitest.Response, 1)
	go func() { login <- w.TryLogin(apitest.Admin, apitest.AdminPIN) }()
	<-started
	me := make(chan *apitest.Response, 1)
	go func() { me <- other.Get("/api/me") }()
	select {
	case got := <-me:
		got.Want(200, "")
	case <-time.After(time.Second):
		t.Error("/api/me waits for a login")
	}
	release()
	(<-login).Want(200, "")
}

func TestAPersonsCheckWaitsOnlyForTheirOwn(t *testing.T) {
	w := apitest.New(t, nil)
	lena := w.AddPerson(apitest.Person{Name: "Lena"})
	wrong := errors.New("wrong")
	started, release := heldCheck(t, w)
	checks := make(chan error, 2)
	check := func(ctx context.Context, id int64, pin string) {
		_, err := w.Pins.Check(ctx, id, pin, "", wrong)
		checks <- err
	}
	go check(t.Context(), 1, apitest.AdminPIN)
	<-started
	// The same person's next check waits, but no longer than its request
	ctx, leave := context.WithTimeout(t.Context(), 20*time.Millisecond)
	defer leave()
	if _, err := w.Pins.Check(ctx, 1, apitest.AdminPIN, "", wrong); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("%v, want the request's end", err)
	}
	go check(t.Context(), lena.ID, "5678")
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Error("Lena waits for the Admin")
	}
	release()
	for range 2 {
		if err := <-checks; err != nil {
			t.Error(err)
		}
	}
	// The one that left isn't in the way
	if _, err := w.Pins.Check(t.Context(), 1, apitest.AdminPIN, "", wrong); err != nil {
		t.Error(err)
	}
}

// Hanging up before the answer doesn't make a guess free, nor does it block the next login.
func TestARequestThatWentAwayStillCounts(t *testing.T) {
	w := apitest.New(t, nil)
	verify, wrong := w.Pins.Verify, errors.New("wrong")
	ctx, leave := context.WithCancel(t.Context())
	w.Pins.Verify = func(pin, hash string) bool {
		leave()
		return verify(pin, hash)
	}
	if _, err := w.Pins.Check(ctx, 1, "0000", "", wrong); err != wrong {
		t.Errorf("%v, want wrong", err)
	}
	wantTries(t, w, 1, 0)
	w.Login(apitest.Admin)
}

func TestAPanicDoesntKeepThePersonLocked(t *testing.T) {
	w := apitest.New(t, nil)
	verify := w.Pins.Verify
	w.Pins.Verify = func(string, string) bool { panic("broken") }
	func() {
		defer func() {
			if recover() == nil {
				t.Error("no panic")
			}
		}()
		w.TryLogin(apitest.Admin, apitest.AdminPIN)
	}()
	w.Pins.Verify = verify
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if _, err := w.Pins.Check(ctx, 1, apitest.AdminPIN, "", errors.New("wrong")); err != nil {
		t.Error(err)
	}
}

// A person deleted, or a browser forgotten, while the PIN is checked.
func TestWhatIsGoneAfterTheCheck(t *testing.T) {
	wrong := errors.New("wrong")
	for _, c := range []struct {
		gone, pin string
		want      error
		failed    int64
	}{
		{"DELETE FROM known_devices", "0000", wrong, 1},
		{"DELETE FROM known_devices", "5678", nil, 0},
		{"DELETE FROM people WHERE name = 'Lena'", "5678", wrong, -1},
	} {
		w := apitest.New(t, nil)
		lena := w.AddPerson(apitest.Person{Name: "Lena"})
		secret, err := w.Pins.RememberDevice(t.Context(), lena.ID, "")
		if err != nil {
			t.Fatal(err)
		}
		verify := w.Pins.Verify
		w.Pins.Verify = func(pin, hash string) bool {
			w.Exec(c.gone)
			return verify(pin, hash)
		}
		if _, err := w.Pins.Check(t.Context(), lena.ID, c.pin, secret, wrong); err != c.want {
			t.Errorf("%s, %s: %v, want %v", c.gone, c.pin, err, c.want)
		}
		// No browser to count against: then the person
		if c.failed >= 0 && w.Person("Lena").FailedLogins != c.failed {
			t.Errorf("%s, %s: %d wrong PINs, want %d", c.gone, c.pin, w.Person("Lena").FailedLogins, c.failed)
		}
	}
}

// The person's own change: somebody else's new PIN, set after the check, stays.
func TestAPINChangedAfterTheCheckStays(t *testing.T) {
	w := apitest.New(t, nil)
	wrong := errors.New("wrong")
	checked, err := w.Pins.Check(t.Context(), 1, apitest.AdminPIN, "", wrong)
	if err != nil {
		t.Fatal(err)
	}
	changed, err := w.Pins.Change(t.Context(), checked, "2468", wrong)
	if err != nil || changed.TokenVersion != checked.TokenVersion+1 {
		t.Fatalf("version %d, %v", changed.TokenVersion, err)
	}
	if _, err := w.Pins.Change(t.Context(), checked, "1357", wrong); err != wrong {
		t.Errorf("%v, want wrong", err)
	}
	w.Login(apitest.Admin, "2468")
}

func TestANewPINLiftsTheLock(t *testing.T) {
	w := apitest.New(t, nil)
	wrongPINs(t, w.Device())
	hash, err := w.Pins.Hash("2468")
	if err != nil {
		t.Fatal(err)
	}
	if err := pins.SetNew(t.Context(), q.New(w.DB), 1, hash); err != nil {
		t.Fatal(err)
	}
	wantTries(t, w, 0, 0)
	w.TryLogin(apitest.Admin, apitest.AdminPIN).Want(401, "wrong_name_or_pin")
	w.Login(apitest.Admin, "2468")
}

// A fault of the database is neither a wrong PIN nor a try.
func TestAFaultyDatabaseIsNoWrongPIN(t *testing.T) {
	for _, c := range []struct{ broken, pin string }{
		{"ALTER TABLE known_devices RENAME TO gone", apitest.AdminPIN},
		{"ALTER TABLE known_devices RENAME TO gone", "0000"},
		{"CREATE TRIGGER broken BEFORE UPDATE ON people BEGIN SELECT RAISE(ABORT, 'disk full'); END", apitest.AdminPIN},
		{"CREATE TRIGGER broken BEFORE UPDATE ON known_devices BEGIN SELECT RAISE(ABORT, 'disk full'); END", "0000"},
		{"ALTER TABLE people RENAME TO gone", apitest.AdminPIN},
		{"ALTER TABLE people RENAME TO gone", "0000"},
	} {
		w := apitest.New(t, nil)
		w.Login(apitest.Admin)
		w.Exec(c.broken)
		got := w.TryLogin(apitest.Admin, c.pin)
		if got.Want(500, "unexpected error occurred"); got.Header["Set-Cookie"] != nil {
			t.Errorf("%s: cookies %q", c.broken, got.Header["Set-Cookie"])
		}
		if !strings.Contains(c.broken, "people RENAME") {
			wantTries(t, w, 0, 0)
		}
		if logged := w.Logs(); logged == "" || strings.Contains(logged, w.Cookie(auth.DeviceCookie)) {
			t.Errorf("%s: logged %q, want the fault alone", c.broken, logged)
		}
	}
}

func TestAPythonHashIsAccepted(t *testing.T) {
	w := apitest.New(t, nil)
	w.Exec("UPDATE people SET pin_hash = ?", "$2b$12$N8ILPxohG18nEpbIyOeBe.7vU4Hbriz88uCNgSOZTYRf/teP3OA4O")
	w.TryLogin(apitest.Admin, "1235").Want(401, "wrong_name_or_pin")
	w.Login(apitest.Admin)
	// What is no hash at all fits no PIN
	w.Exec("UPDATE people SET pin_hash = 'nonsense'")
	w.TryLogin(apitest.Admin, apitest.AdminPIN).Want(401, "wrong_name_or_pin")
}
