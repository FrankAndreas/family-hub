// Package family has the people of the family.
package family

import (
	"context"
	"crypto/rand"
	"database/sql"
	"fmt"
	"log/slog"
	"math/big"
	"regexp"
	"time"

	"github.com/frankandreas/family-hub/backend/internal/db"
	"github.com/frankandreas/family-hub/backend/internal/db/q"
	"github.com/frankandreas/family-hub/backend/internal/pins"
	"github.com/frankandreas/family-hub/backend/internal/pytext"
)

// The roles, as stored.
const (
	Parent = "PARENT"
	Child  = "CHILD"
)

var fourDigits = regexp.MustCompile(`\A[0-9]{4}\z`)

// SeedAdmin creates the parent "Admin" in a database without people and returns their PIN: this one if it is a PIN,
// else a random one. cost is the PIN hash's (bcrypt).
func SeedAdmin(ctx context.Context, conn *sql.DB, pin string, cost int) (initialPIN string, created bool, err error) {
	people, err := q.New(conn).AnyPeople(ctx)
	if err != nil {
		return "", false, fmt.Errorf("looking for people: %w", err)
	}
	if people {
		return "", false, nil
	}
	if !fourDigits.MatchString(pin) {
		if pin != "" {
			slog.Warn("INITIAL_ADMIN_PIN must be 4 digits; using a random PIN instead")
		}
		n, err := rand.Int(rand.Reader, big.NewInt(10_000))
		if err != nil {
			return "", false, fmt.Errorf("making a random PIN: %w", err)
		}
		pin = fmt.Sprintf("%04d", n)
	}
	hash, err := pins.HashPIN(pin, cost)
	if err != nil {
		return "", false, err
	}
	const name = "Admin"
	if _, err := q.New(conn).AddPerson(ctx, q.AddPersonParams{
		Name: name, NameKey: pytext.NameKey(name), PinHash: hash, Role: Parent, Active: true,
		CreatedAt: db.Time{Time: time.Now()},
	}); err != nil {
		return "", false, fmt.Errorf("adding the first parent: %w", err)
	}
	return pin, true, nil
}
