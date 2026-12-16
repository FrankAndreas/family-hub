package pins_test

import (
	"testing"

	"golang.org/x/crypto/bcrypt"

	"github.com/frankandreas/family-hub/backend/internal/pins"
)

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
