package family

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"

	"github.com/frankandreas/family-hub/backend/internal/apierr"
	"github.com/frankandreas/family-hub/backend/internal/db"
	"github.com/frankandreas/family-hub/backend/internal/db/q"
	"github.com/frankandreas/family-hub/backend/internal/links"
	"github.com/frankandreas/family-hub/backend/internal/pins"
)

// A forgotten PIN (spec 2026-10-30 hub hardening, part 3): a link by e-mail, or printed on the NAS (`hub reset-pin
// <name>`). Nothing tells a stranger whether a name or an address exists.

var resetTexts = map[string]mailText{
	"de": {
		"Familien-Hub: neue PIN",
		"Hallo {name}\n\n" +
			"Mit diesem Link setzt du eine neue PIN für den Familien-Hub:\n\n{link}\n\n" +
			"Er funktioniert nur zu Hause und 30 Minuten lang. Hast du keine neue PIN verlangt, kannst du diese " +
			"E-Mail einfach löschen.",
	},
	"en": {
		"Family hub: new PIN",
		"Hello {name}\n\n" +
			"Use this link to set a new PIN for the family hub:\n\n{link}\n\n" +
			"It only works at home, for 30 minutes. If you didn't ask for a new PIN, just delete this e-mail.",
	},
}

// RequestReset mails a reset link to the person with this name, if they are active, have an address and haven't had
// too many links in the last hour. It never tells which case it was; an error is a fault of the database.
func (f *People) RequestReset(ctx context.Context, name string) error {
	if !f.mailer.Configured() {
		return nil
	}
	var p q.Person
	var link string
	var ok bool
	// The person and the link in one transaction: a change of the address ends the open links, and none may be made for
	// the old one after that
	err := db.InTx(ctx, f.db, func(tx *q.Queries) (err error) {
		if p, ok, err = activeNamed(ctx, tx, name); err != nil || !ok {
			return err
		}
		if ok = p.Email.Valid; !ok {
			return nil
		}
		link, ok, err = f.links.CreateLimited(ctx, tx, links.PINReset, p.ID, "")
		return err
	})
	if err != nil || !ok {
		return err
	}
	text := resetTexts[Language(p, f.settings)]
	f.mailer.SendLink(p.Email.String, text.subject, text.fill(p.Name, link), link, "PIN reset")
	return nil
}

// ResetLink is a new reset link for the active person with this name, for the NAS; false without one.
func (f *People) ResetLink(ctx context.Context, name string) (p q.Person, link string, ok bool, err error) {
	err = db.InTx(ctx, f.db, func(tx *q.Queries) (err error) {
		if p, ok, err = activeNamed(ctx, tx, name); err != nil || !ok {
			return err
		}
		link, err = f.links.Create(ctx, tx, links.PINReset, p.ID, "")
		return err
	})
	if err != nil || !ok {
		return q.Person{}, "", false, err
	}
	return p, link, true, nil
}

// ConfirmReset sets the new PIN with a reset link: it ends the person's logins, lifts a lock and every other open link.
// Using the link, the new PIN and ending the others are one transaction: of two links of one person used at the same
// moment only one works (hub hardening 2026-12-17).
func (f *People) ConfirmReset(ctx context.Context, token, pin string) error {
	invalid := apierr.New(http.StatusBadRequest, "reset_link_invalid", nil)
	// A link that doesn't work costs no hashing
	open, err := f.links.ResetOpen(ctx, token)
	if err != nil {
		return err
	}
	if !open {
		return invalid
	}
	// Slow on purpose, so not while the database is held
	hash, err := f.pins.Hash(pin)
	if err != nil {
		return err
	}
	refused := false
	err = db.InTx(ctx, f.db, func(tx *q.Queries) error {
		link, ok, err := f.links.ClaimIn(ctx, tx, links.PINReset, token)
		if err != nil {
			return err
		}
		if !ok {
			// Used, ended or expired meanwhile
			refused = true
			return nil
		}
		p, err := tx.PersonByID(ctx, link.PersonID)
		if errors.Is(err, sql.ErrNoRows) || err == nil && !p.Active {
			// The link stays used
			refused = true
			return nil
		}
		if err != nil {
			return fmt.Errorf("reading a person: %w", err)
		}
		if err := pins.SetNew(ctx, tx, p.ID, hash); err != nil {
			return fmt.Errorf("storing a new PIN: %w", err)
		}
		return f.links.EndOpen(ctx, tx, links.PINReset, p.ID)
	})
	if err != nil {
		return err
	}
	if refused {
		return invalid
	}
	return nil
}
