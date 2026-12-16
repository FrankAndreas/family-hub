package family

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/frankandreas/family-hub/backend/internal/apierr"
	"github.com/frankandreas/family-hub/backend/internal/db"
	"github.com/frankandreas/family-hub/backend/internal/db/q"
	"github.com/frankandreas/family-hub/backend/internal/links"
	"github.com/frankandreas/family-hub/backend/internal/pytext"
)

// A person's e-mail address counts only once a link mailed to it was opened (security review 2026-10-30): the address is
// the Cloudflare login and the way back in with a forgotten PIN, so a parent must not be able to hand someone else's
// address to a child or a new person. Until then it waits in email_pending.
//
// Without the mail settings, or when the mail is lost, `hub confirm-email <name>` prints the link on the NAS.

// mailText is a mail in one language; the body has {name} and {link}.
type mailText struct{ subject, body string }

func (m mailText) fill(name, link string) string {
	return strings.NewReplacer("{name}", name, "{link}", link).Replace(m.body)
}

var confirmTexts = map[string]mailText{
	"de": {
		"Familien-Hub: E-Mail-Adresse bestätigen",
		"Hallo {name}\n\n" +
			"Im Familien-Hub wurde diese Adresse für dich eingetragen. Mit diesem Link bestätigst du sie:\n\n{link}\n\n" +
			"Er funktioniert nur zu Hause und 24 Stunden lang. Kennst du den Familien-Hub nicht, lösche diese E-Mail " +
			"einfach: ohne Bestätigung gilt die Adresse nicht.",
	},
	"en": {
		"Family hub: confirm your e-mail address",
		"Hello {name}\n\n" +
			"This address was entered for you in the family hub. Use this link to confirm it:\n\n{link}\n\n" +
			"It only works at home, for 24 hours. If you don't know the family hub, just delete this e-mail: without " +
			"confirmation the address doesn't count.",
	},
}

// address is how an address is stored: Cloudflare's "Lena@Example.ch" is the same person as "lena@example.ch".
func address(email sql.NullString) sql.NullString {
	email.String = pytext.Casefold(email.String)
	return email
}

// setAddress is a parent's change of the person's address, for the caller to store. Clearing it counts at once; a new one
// waits for its confirmation, and confirm says that a mail is due (sendConfirmation, after the transaction).
func (f *People) setAddress(ctx context.Context, tx *q.Queries, p *q.Person, email sql.NullString) (confirm bool, err error) {
	confirm = email.Valid && email != p.Email
	if confirm || !email.Valid && p.Email.Valid {
		// The old address may be the reason for the change: the reset links mailed there stop working now
		if err := f.links.EndOpen(ctx, tx, links.PINReset, p.ID); err != nil {
			return false, err
		}
	}
	if confirm {
		p.EmailPending = email
	} else {
		p.Email, p.EmailPending = email, sql.NullString{}
	}
	return confirm, f.links.EndOpen(ctx, tx, links.EmailConfirm, p.ID)
}

// sendConfirmation mails a link to the person's waiting address, if mails are set up and the hourly limit allows.
func (f *People) sendConfirmation(ctx context.Context, id int64) error {
	if !f.mailer.Configured() {
		return nil
	}
	var p q.Person
	var link string
	send := false
	err := db.InTx(ctx, f.db, func(tx *q.Queries) (err error) {
		// As stored now: the address may have changed again, or the person be gone
		p, err = tx.PersonByID(ctx, id)
		if errors.Is(err, sql.ErrNoRows) || err == nil && !p.EmailPending.Valid {
			return nil
		}
		if err != nil {
			return fmt.Errorf("reading a person: %w", err)
		}
		link, send, err = f.links.CreateLimited(ctx, tx, links.EmailConfirm, id, p.EmailPending.String)
		return err
	})
	if err != nil || !send {
		return err
	}
	text := confirmTexts[Language(p, f.settings)]
	f.mailer.SendLink(p.EmailPending.String, text.subject, text.fill(p.Name, link), link, "Confirmation")
	return nil
}

// ConfirmLink is a new link to confirm the waiting address of the active person with this name, for the NAS; false
// without one.
func (f *People) ConfirmLink(ctx context.Context, name string) (p q.Person, link string, ok bool, err error) {
	err = db.InTx(ctx, f.db, func(tx *q.Queries) (err error) {
		if p, ok, err = activeNamed(ctx, tx, name); err != nil || !ok {
			return err
		}
		if ok = p.EmailPending.Valid; !ok {
			return nil
		}
		link, err = f.links.Create(ctx, tx, links.EmailConfirm, p.ID, p.EmailPending.String)
		return err
	})
	if err != nil || !ok {
		return q.Person{}, "", false, err
	}
	return p, link, true, nil
}

// ConfirmAddress uses a confirmation link: the address it was mailed to becomes the person's.
func (f *People) ConfirmAddress(ctx context.Context, token string) error {
	invalid := apierr.New(http.StatusBadRequest, "email_link_invalid", nil)
	link, ok, err := f.links.Claim(ctx, links.EmailConfirm, token)
	if err != nil {
		return err
	}
	if !ok {
		return invalid
	}
	return db.InTx(ctx, f.db, func(tx *q.Queries) error {
		p, err := tx.PersonByID(ctx, link.PersonID)
		if errors.Is(err, sql.ErrNoRows) {
			return invalid
		}
		if err != nil {
			return fmt.Errorf("reading a person: %w", err)
		}
		email := sql.NullString{String: link.Email, Valid: true}
		if !p.Active || p.EmailPending != email {
			return invalid
		}
		if err := free(ctx, tx, nil, email, p.ID); err != nil {
			return err
		}
		p.Email, p.EmailPending = email, sql.NullString{}
		if _, err := update(ctx, tx, p); err != nil {
			return err
		}
		if err := f.links.EndOpen(ctx, tx, links.EmailConfirm, p.ID); err != nil {
			return err
		}
		return f.links.EndOpen(ctx, tx, links.PINReset, p.ID)
	})
}
