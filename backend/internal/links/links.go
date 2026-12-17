// Package links has the one-time links for a person: a forgotten PIN or a new e-mail address, mailed or printed on the
// NAS. Only the token's SHA-256 is kept, and the token sits after "#", which browsers never send, so no access log holds
// it. A link works once, until it expires; at most a few are made per person and hour. An hour after it expired a link is
// deleted (DropExpired): an address confirmation holds the address it went to, which mustn't stay for years.
package links

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"time"

	"github.com/frankandreas/family-hub/backend/internal/db"
	"github.com/frankandreas/family-hub/backend/internal/db/q"
)

// Kind is what a link is for.
type Kind int

const (
	// PINReset sets a forgotten PIN.
	PINReset Kind = iota
	// EmailConfirm confirms the address it was mailed to.
	EmailConfirm
)

// MaxPerHour is how many links of a kind CreateLimited makes for a person in an hour.
const MaxPerHour = 3

// keepExpired: a link counts towards the limit per hour for an hour after it was made, so it stays that long after
// expiring.
const keepExpired = time.Hour

// page is the hub's page the link opens.
func (k Kind) page() string {
	if k == EmailConfirm {
		return "confirm-email"
	}
	return "reset-pin"
}

func (k Kind) lifetime() time.Duration {
	if k == EmailConfirm {
		return 24 * time.Hour
	}
	return 30 * time.Minute
}

// Links are the links in a database.
type Links struct {
	db        *sql.DB
	publicURL string
	now       func() time.Time
}

// New is for links to the hub at this address, without a trailing "/"; with "" a link is only its path.
func New(conn *sql.DB, publicURL string, now func() time.Time) *Links {
	return &Links{conn, publicURL, now}
}

// Create makes a link: the full address, or only the path without the hub's. email is the address an EmailConfirm
// confirms. Old links go first (DropExpired).
func (l *Links) Create(ctx context.Context, tx *q.Queries, k Kind, personID int64, email string) (url string, err error) {
	if err := l.DropExpired(ctx, tx); err != nil {
		return "", err
	}
	random := make([]byte, 32)
	_, _ = rand.Read(random) // never fails
	token := base64.RawURLEncoding.EncodeToString(random)
	created := l.now()
	expires := db.Time{Time: created.Add(k.lifetime())}
	if k == EmailConfirm {
		err = tx.AddEmailConfirm(ctx, q.AddEmailConfirmParams{
			PersonID: personID, Email: email, TokenHash: hash(token), CreatedAt: db.Time{Time: created}, ExpiresAt: expires,
		})
	} else {
		err = tx.AddPINReset(ctx, q.AddPINResetParams{
			PersonID: personID, TokenHash: hash(token), CreatedAt: db.Time{Time: created}, ExpiresAt: expires,
		})
	}
	if err != nil {
		return "", fmt.Errorf("adding a link: %w", err)
	}
	return l.publicURL + "/" + k.page() + "#token=" + token, nil
}

// CreateLimited is Create, unless the person had MaxPerHour of this kind in the last hour (ok is false). Counting and
// adding share the caller's transaction, so requests at once can't pass the limit.
func (l *Links) CreateLimited(ctx context.Context, tx *q.Queries, k Kind, personID int64, email string) (url string, ok bool, err error) {
	var recent int64
	since := db.Time{Time: l.now().Add(-time.Hour)}
	if k == EmailConfirm {
		recent, err = tx.EmailConfirmsSince(ctx, q.EmailConfirmsSinceParams{PersonID: personID, CreatedAt: since})
	} else {
		recent, err = tx.PINResetsSince(ctx, q.PINResetsSinceParams{PersonID: personID, CreatedAt: since})
	}
	if err != nil {
		return "", false, fmt.Errorf("counting links: %w", err)
	}
	if recent >= MaxPerHour {
		return "", false, nil
	}
	url, err = l.Create(ctx, tx, k, personID, email)
	return url, err == nil, err
}

// Claimed is whom a used link is for, and the address it confirms (EmailConfirm).
type Claimed struct {
	PersonID int64
	Email    string
}

// Claim is the link this token opens, now used; false if it is unknown, used or expired. It is its own transaction, so
// the link stays used even when what the caller does next fails (the address confirmation uses it). A reset link is
// claimed with ClaimIn instead.
func (l *Links) Claim(ctx context.Context, k Kind, token string) (claimed Claimed, ok bool, err error) {
	err = db.InTx(ctx, l.db, func(tx *q.Queries) (err error) {
		claimed, ok, err = l.ClaimIn(ctx, tx, k, token)
		return err
	})
	return claimed, ok, err
}

// ClaimIn is Claim in the caller's transaction: the link is used only if it commits. A PIN reset claims its link in the
// transaction that stores the new PIN and ends the person's other links, so if storing fails, the claim is rolled back
// with it and the link still works.
func (l *Links) ClaimIn(ctx context.Context, tx *q.Queries, k Kind, token string) (Claimed, bool, error) {
	var claimed Claimed
	var err error
	now := db.NullTime{V: db.Time{Time: l.now()}, Valid: true}
	if k == EmailConfirm {
		var found q.ClaimEmailConfirmRow
		found, err = tx.ClaimEmailConfirm(ctx, q.ClaimEmailConfirmParams{Now: now, TokenHash: hash(token)})
		claimed = Claimed{found.PersonID, found.Email}
	} else {
		claimed.PersonID, err = tx.ClaimPINReset(ctx, q.ClaimPINResetParams{Now: now, TokenHash: hash(token)})
	}
	if errors.Is(err, sql.ErrNoRows) {
		return Claimed{}, false, nil
	}
	if err != nil {
		return Claimed{}, false, fmt.Errorf("using a link: %w", err)
	}
	return claimed, true, nil
}

// ResetOpen tells whether the reset link with this token still works, without using it.
func (l *Links) ResetOpen(ctx context.Context, token string) (bool, error) {
	open, err := q.New(l.db).PINResetOpen(ctx, q.PINResetOpenParams{TokenHash: hash(token), Now: db.Time{Time: l.now()}})
	if err != nil {
		return false, fmt.Errorf("looking for a link: %w", err)
	}
	return open, nil
}

// EndOpen ends the person's open links of this kind.
func (l *Links) EndOpen(ctx context.Context, tx *q.Queries, k Kind, personID int64) (err error) {
	now := db.NullTime{V: db.Time{Time: l.now()}, Valid: true}
	if k == EmailConfirm {
		err = tx.EndEmailConfirms(ctx, q.EndEmailConfirmsParams{UsedAt: now, PersonID: personID})
	} else {
		err = tx.EndPINResets(ctx, q.EndPINResetsParams{UsedAt: now, PersonID: personID})
	}
	if err != nil {
		return fmt.Errorf("ending links: %w", err)
	}
	return nil
}

// HasOpen tells whether the person has a link of this kind that still works.
func (l *Links) HasOpen(ctx context.Context, k Kind, personID int64) (open bool, err error) {
	now := db.Time{Time: l.now()}
	if k == EmailConfirm {
		open, err = q.New(l.db).HasEmailConfirm(ctx, q.HasEmailConfirmParams{PersonID: personID, ExpiresAt: now})
	} else {
		open, err = q.New(l.db).HasPINReset(ctx, q.HasPINResetParams{PersonID: personID, ExpiresAt: now})
	}
	if err != nil {
		return false, fmt.Errorf("looking for links: %w", err)
	}
	return open, nil
}

// DropExpired deletes the links of every kind that expired more than keepExpired ago, used or not (privacy review
// 2026-11-07).
func (l *Links) DropExpired(ctx context.Context, tx *q.Queries) error {
	before := db.Time{Time: l.now().Add(-keepExpired)}
	if err := tx.DropPINResets(ctx, before); err != nil {
		return fmt.Errorf("dropping expired links: %w", err)
	}
	if err := tx.DropEmailConfirms(ctx, before); err != nil {
		return fmt.Errorf("dropping expired links: %w", err)
	}
	return nil
}

func hash(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}
