// Package pins has the PINs people log in with at home: checking them, locking a person after too many wrong ones, and
// the browsers a person logged in with before (spec 2026-10-29, security review 2026-10-30).
package pins

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"sync"
	"time"

	"golang.org/x/crypto/bcrypt"

	"github.com/frankandreas/family-hub/backend/internal/apierr"
	"github.com/frankandreas/family-hub/backend/internal/db"
	"github.com/frankandreas/family-hub/backend/internal/db/q"
	"github.com/frankandreas/family-hub/backend/internal/pytext"
)

// Cost is bcrypt's for the PINs, as in the Python backend before (its hashes are in the database).
const Cost = 12

// A 4-digit PIN is guessable, so a few wrong tries lock the person. Each lock in a row doubles the next one, up to a
// day: then about 5 guesses a day are left.
const (
	MaxFailedLogins = 5
	lockDuration    = 15 * time.Minute
	maxLockDuration = 24 * time.Hour
)

// MaxDevices is how many known browsers are kept per person; the oldest is forgotten first.
const MaxDevices = 20

// Pins checks the PINs of the people in a database.
type Pins struct {
	// Verify tells whether the PIN has this hash. Tests replace it, to act while a PIN is checked.
	Verify func(pin, hash string) bool

	db   *sql.DB
	now  func() time.Time
	cost int

	// One check per person at a time (security review 2026-10-29): parallel guesses would each read the same count of
	// wrong PINs while bcrypt runs, and get far more tries than MaxFailedLogins. The backend is one process, so a lock
	// in memory is enough.
	mu       sync.Mutex
	checking map[int64]chan struct{} // by person: full while a check runs
}

// New is for the people in this database; new PINs are hashed at this cost.
func New(conn *sql.DB, now func() time.Time, cost int) *Pins {
	return &Pins{Verify: verify, db: conn, now: now, cost: cost, checking: map[int64]chan struct{}{}}
}

// HashPIN is how a PIN is stored: bcrypt at this cost. It is slow on purpose, so never call it in a transaction.
func HashPIN(pin string, cost int) (string, error) {
	hash, err := bcrypt.GenerateFromPassword([]byte(pin), cost)
	if err != nil {
		return "", fmt.Errorf("hashing a PIN: %w", err)
	}
	return string(hash), nil
}

// verify takes a hash that isn't bcrypt's for one that no PIN fits.
func verify(pin, hash string) bool {
	return bcrypt.CompareHashAndPassword([]byte(hash), []byte(pin)) == nil
}

// Hash is HashPIN at the cost of these PINs.
func (p *Pins) Hash(pin string) (string, error) { return HashPIN(pin, p.cost) }

// SetNew gives the person a new PIN, by its hash. It ends every login made with the old one and lifts a lock.
func SetNew(ctx context.Context, tx *q.Queries, personID int64, hash string) error {
	return tx.SetPIN(ctx, q.SetPINParams{PinHash: hash, ID: personID})
}

// Change gives the person a new PIN after Check (checked is what it returned) and returns them as stored then. If
// somebody else has changed the PIN since, that one stays and the error is `wrong`.
func (p *Pins) Change(ctx context.Context, checked q.Person, pin string, wrong error) (q.Person, error) {
	hash, err := p.Hash(pin)
	if err != nil {
		return q.Person{}, err
	}
	var changed q.Person
	err = db.InTx(ctx, p.db, func(tx *q.Queries) error {
		now, err := tx.PersonByID(ctx, checked.ID)
		if errors.Is(err, sql.ErrNoRows) || err == nil && now.PinHash != checked.PinHash {
			return wrong
		}
		if err != nil {
			return apierr.Failed(ctx, "reading the person", err)
		}
		if err := SetNew(ctx, tx, checked.ID, hash); err != nil {
			return apierr.Failed(ctx, "storing the new PIN", err)
		}
		if changed, err = tx.PersonByID(ctx, checked.ID); err != nil {
			return apierr.Failed(ctx, "reading the person", err)
		}
		return nil
	})
	if err != nil {
		return q.Person{}, err
	}
	return changed, nil
}

// Authenticate is the active person with this name and PIN, as Check returns them.
func (p *Pins) Authenticate(ctx context.Context, name, pin, device string) (q.Person, error) {
	wrong := apierr.New(http.StatusUnauthorized, "wrong_name_or_pin", nil)
	person, err := q.New(p.db).PersonByNameKey(ctx, pytext.NameKey(name))
	if errors.Is(err, sql.ErrNoRows) || err == nil && !person.Active {
		return q.Person{}, wrong
	}
	if err != nil {
		return q.Person{}, apierr.Failed(ctx, "looking up a name", err)
	}
	if person, err = p.Check(ctx, person.ID, pin, device, wrong); err != nil {
		return q.Person{}, err
	}
	if !person.Active {
		// Deactivated meanwhile
		return q.Person{}, wrong
	}
	return person, nil
}

// Check checks the person's PIN, counts wrong ones and locks the person after too many. It returns the person as stored
// after the check; a refusal is `wrong` or 429 "locked" with "minutes", any other error a fault that counts as no try.
//
// device is the browser's secret, "" without one. From a browser the person logged in with before, the lock doesn't
// apply and wrong PINs count against that browser alone: after MaxFailedLogins of them it is unknown again.
func (p *Pins) Check(ctx context.Context, personID int64, pin, device string, wrong error) (q.Person, error) {
	done, err := p.begin(ctx, personID)
	if err != nil {
		return q.Person{}, err
	}
	defer done()

	person, known, err := find(ctx, q.New(p.db), personID, device)
	if errors.Is(err, sql.ErrNoRows) {
		return q.Person{}, wrong
	}
	if err != nil {
		return q.Person{}, err
	}
	now := p.now()
	if left := person.LockedUntil.V.Sub(now); known == nil && person.LockedUntil.Valid && left > 0 {
		minutes := int((left + time.Minute - 1) / time.Minute)
		return q.Person{}, apierr.New(http.StatusTooManyRequests, "locked", map[string]any{"minutes": minutes})
	}

	// Slow on purpose, so not while the database is held
	checked := person.PinHash
	correct := p.Verify(pin, checked)

	// Hanging up doesn't make a guess free: from here on the request's end doesn't matter
	ctx = context.WithoutCancel(ctx)
	refused := false
	err = db.InTx(ctx, p.db, func(tx *q.Queries) error {
		person, known, err = find(ctx, tx, personID, device)
		if errors.Is(err, sql.ErrNoRows) || err == nil && person.PinHash != checked {
			// Deleted, or a new PIN meanwhile: what was checked is no longer the question, so nothing is counted
			refused = true
			return nil
		}
		if err != nil {
			return err
		}
		if !correct {
			// The count is stored although the request fails
			refused = true
			return countWrong(ctx, tx, person, known, now)
		}
		if known != nil {
			if err := tx.SetDeviceTries(ctx, q.SetDeviceTriesParams{FailedLogins: 0, ID: known.ID}); err != nil {
				return apierr.Failed(ctx, "clearing a browser's wrong PINs", err)
			}
		}
		person, err = tx.SetTries(ctx, q.SetTriesParams{ID: personID})
		if err != nil {
			return apierr.Failed(ctx, "clearing the wrong PINs", err)
		}
		return nil
	})
	if err != nil {
		return q.Person{}, err
	}
	if refused {
		return q.Person{}, wrong
	}
	return person, nil
}

// begin waits until no other check of this person runs, at most until ctx ends; done lets the next one in.
func (p *Pins) begin(ctx context.Context, personID int64) (done func(), err error) {
	p.mu.Lock()
	running, ok := p.checking[personID]
	if !ok {
		running = make(chan struct{}, 1)
		p.checking[personID] = running
	}
	p.mu.Unlock()
	select {
	case running <- struct{}{}:
		return func() { <-running }, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// find reads the person (sql.ErrNoRows: there is none) and the browser, nil if the person doesn't know it.
func find(ctx context.Context, tx *q.Queries, personID int64, device string) (q.Person, *q.KnownDevice, error) {
	person, err := tx.PersonByID(ctx, personID)
	if errors.Is(err, sql.ErrNoRows) {
		return q.Person{}, nil, err
	}
	if err != nil {
		return q.Person{}, nil, apierr.Failed(ctx, "reading the person", err)
	}
	known, err := knownDevice(ctx, tx, personID, device)
	return person, known, err
}

func knownDevice(ctx context.Context, tx *q.Queries, personID int64, secret string) (*q.KnownDevice, error) {
	if secret == "" {
		return nil, nil
	}
	known, err := tx.KnownDevice(ctx, q.KnownDeviceParams{PersonID: personID, SecretHash: secretHash(secret)})
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, apierr.Failed(ctx, "looking up the browser", err)
	}
	return &known, nil
}

// countWrong counts a wrong PIN against the browser if the person knows it, else against the person.
func countWrong(ctx context.Context, tx *q.Queries, person q.Person, known *q.KnownDevice, now time.Time) error {
	var err error
	switch {
	case known != nil && known.FailedLogins+1 >= MaxFailedLogins:
		err = tx.ForgetDevice(ctx, known.ID)
	case known != nil:
		err = tx.SetDeviceTries(ctx, q.SetDeviceTriesParams{FailedLogins: known.FailedLogins + 1, ID: known.ID})
	default:
		tries := q.SetTriesParams{
			ID: person.ID, FailedLogins: person.FailedLogins + 1, Lockouts: person.Lockouts, LockedUntil: person.LockedUntil,
		}
		if tries.FailedLogins >= MaxFailedLogins {
			tries.FailedLogins = 0
			tries.Lockouts++
			tries.LockedUntil = db.NullTime{V: db.Time{Time: now.Add(lockFor(tries.Lockouts))}, Valid: true}
		}
		_, err = tx.SetTries(ctx, tries)
	}
	if err != nil {
		return apierr.Failed(ctx, "counting a wrong PIN", err)
	}
	return nil
}

// lockFor is 15, 30, 60, ... minutes for the first, second, third lock in a row; at most a day.
func lockFor(lockouts int64) time.Duration {
	doubled := min(max(lockouts-1, 0), 10)
	return min(lockDuration<<doubled, maxLockDuration)
}

// Knows tells whether the person logged in with the browser of this secret before.
func (p *Pins) Knows(ctx context.Context, personID int64, secret string) (bool, error) {
	known, err := knownDevice(ctx, q.New(p.db), personID, secret)
	return known != nil, err
}

// RememberDevice makes this browser known for the person, after a correct login. kept is the secret for its cookie: the
// one it has, or a new one ("" was given).
func (p *Pins) RememberDevice(ctx context.Context, personID int64, secret string) (kept string, err error) {
	if secret == "" {
		random := make([]byte, 32)
		_, _ = rand.Read(random) // never fails
		secret = base64.RawURLEncoding.EncodeToString(random)
	}
	err = db.InTx(ctx, p.db, func(tx *q.Queries) error {
		known, err := knownDevice(ctx, tx, personID, secret)
		if err != nil || known != nil {
			return err
		}
		if err := tx.AddKnownDevice(ctx, q.AddKnownDeviceParams{
			PersonID: personID, SecretHash: secretHash(secret), CreatedAt: db.Time{Time: p.now()},
		}); err != nil {
			return apierr.Failed(ctx, "remembering the browser", err)
		}
		if err := tx.ForgetOldDevices(ctx, q.ForgetOldDevicesParams{PersonID: personID, Keep: MaxDevices}); err != nil {
			return apierr.Failed(ctx, "forgetting old browsers", err)
		}
		return nil
	})
	if err != nil {
		return "", err
	}
	return secret, nil
}

func secretHash(secret string) string {
	sum := sha256.Sum256([]byte(secret))
	return hex.EncodeToString(sum[:])
}
