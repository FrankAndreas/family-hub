package family_test

import (
	"regexp"
	"strings"
	"testing"

	"golang.org/x/crypto/bcrypt"

	"github.com/frankandreas/family-hub/backend/internal/apitest"
	"github.com/frankandreas/family-hub/backend/internal/family"
)

func freshSeed(t *testing.T, w *apitest.World, pin string) string {
	t.Helper()
	w.Exec("DELETE FROM people")
	found, created, err := family.SeedAdmin(t.Context(), w.DB, pin, 4)
	if err != nil || !created {
		t.Fatalf("created %v, %v", created, err)
	}
	return found
}

func TestFirstParentGetsTheConfiguredPIN(t *testing.T) {
	w := apitest.New(t, nil)
	if pin := freshSeed(t, w, "1234"); pin != "1234" {
		t.Errorf("PIN %q", pin)
	}
	admin := w.Person("Admin")
	if admin.Name != "Admin" || admin.NameKey != "admin" || admin.Role != "PARENT" || !admin.Active ||
		admin.Email.Valid || admin.Language.Valid || admin.FailedLogins != 0 || admin.TokenVersion != 0 {
		t.Errorf("%+v", admin)
	}
	// People exist: nobody new
	if pin, created, err := family.SeedAdmin(t.Context(), w.DB, "1234", 4); pin != "" || created || err != nil {
		t.Errorf("the second time: %q %v %v", pin, created, err)
	}
}

func TestAWrongOrMissingAdminPINBecomesARandomOne(t *testing.T) {
	// The last ones are digits elsewhere, but not on the login screen
	for _, pin := range []string{"12ab", "123", "12345", "", "1234\n", "١٢٣٤"} {
		w := apitest.New(t, nil)
		found := freshSeed(t, w, pin)
		// Never the wrong one itself: a PIN of another length can't be typed on the login screen
		if !regexp.MustCompile(`\A[0-9]{4}\z`).MatchString(found) {
			t.Errorf("%q: PIN %q", pin, found)
		}
		if err := bcrypt.CompareHashAndPassword([]byte(w.Person("Admin").PinHash), []byte(found)); err != nil {
			t.Errorf("%q: %v", pin, err)
		}
		if warned := strings.Contains(w.Logs(), "INITIAL_ADMIN_PIN must be 4 digits"); warned != (pin != "") {
			t.Errorf("%q: warned %v", pin, warned)
		}
	}
}
