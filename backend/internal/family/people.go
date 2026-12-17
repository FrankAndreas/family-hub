package family

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/frankandreas/family-hub/backend/internal/apierr"
	"github.com/frankandreas/family-hub/backend/internal/config"
	"github.com/frankandreas/family-hub/backend/internal/db"
	"github.com/frankandreas/family-hub/backend/internal/db/q"
	"github.com/frankandreas/family-hub/backend/internal/links"
	"github.com/frankandreas/family-hub/backend/internal/mailer"
	"github.com/frankandreas/family-hub/backend/internal/opt"
	"github.com/frankandreas/family-hub/backend/internal/pins"
	"github.com/frankandreas/family-hub/backend/internal/pytext"
)

// People are the family's people in a database, and what may be changed about them. Every rule is checked on what is
// stored at the moment of the change, in its transaction.
type People struct {
	db       *sql.DB
	settings config.Settings
	pins     *pins.Pins
	links    *links.Links
	mailer   *mailer.Mailer
	now      func() time.Time
}

// New is for the people in this database.
func New(conn *sql.DB, s config.Settings, p *pins.Pins, m *mailer.Mailer, now func() time.Time) *People {
	return &People{db: conn, settings: s, pins: p, links: links.New(conn, s.HubPublicURL, now), mailer: m, now: now}
}

// Language is the person's, or the default if they haven't picked one.
func Language(p q.Person, s config.Settings) string {
	if p.Language.String != "" {
		return p.Language.String
	}
	return s.DefaultLanguage
}

// MayChange tells whether the parent may change the person: the children and themselves, never another parent (spec
// 2026-10-30 hub hardening). Between separated parents, one must not take over the other's account.
func MayChange(actor, person q.Person) bool { return person.Role != Parent || person.ID == actor.ID }

// NewPerson is somebody to add; nil is not given.
type NewPerson struct {
	Name, PIN, Role        string
	Email, Color, Language *string
}

// Patch is a change of a person: only what is set. Null empties the address, the colour and the language, and leaves
// the rest as it is.
type Patch struct {
	Name opt.Of[string]
	// CurrentPIN is the parent's own, needed to change their own address (the way back in when the PIN is forgotten) and
	// to give up their own parent role or deactivate themselves.
	CurrentPIN opt.Of[string]
	Role       opt.Of[string]
	Active     opt.Of[bool]
	Email      opt.Of[string]
	Color      opt.Of[string]
	Language   opt.Of[string]
}

// Look is a change of what people pick for themselves, as Patch.
type Look struct {
	Language opt.Of[string]
	Theme    opt.Of[string]
	Color    opt.Of[string]
}

// column is the sent value as it is stored: null is NULL.
func column(v opt.Of[string]) sql.NullString { return sql.NullString{String: v.Value, Valid: !v.Null} }

func columnOf(v *string) sql.NullString {
	if v == nil {
		return sql.NullString{}
	}
	return sql.NullString{String: *v, Valid: true}
}

// given: the key was sent, and not as null.
func given[T any](v opt.Of[T]) bool { return v.Set && !v.Null }

// List is everybody, by name.
func (f *People) List(ctx context.Context) ([]q.Person, error) { return q.New(f.db).People(ctx) }

// Add adds a person for this parent. Their address waits for its confirmation.
func (f *People) Add(ctx context.Context, actor q.Person, n NewPerson) (q.Person, error) {
	hash, err := f.pins.Hash(n.PIN)
	if err != nil {
		return q.Person{}, err
	}
	var added q.Person
	confirm := false
	err = db.InTx(ctx, f.db, func(tx *q.Queries) error {
		if err := stillParent(ctx, tx, actor); err != nil {
			return err
		}
		key, email := pytext.NameKey(n.Name), address(columnOf(n.Email))
		if err := free(ctx, tx, &key, email, 0); err != nil {
			return err
		}
		added, err = tx.AddPerson(ctx, q.AddPersonParams{
			Name: pytext.Strip(n.Name), NameKey: key, PinHash: hash, Role: n.Role, Active: true, Color: columnOf(n.Color),
			Language: columnOf(n.Language), CreatedAt: db.Time{Time: f.now()},
		})
		if err != nil {
			return fmt.Errorf("adding a person: %w", err)
		}
		if confirm, err = f.setAddress(ctx, tx, &added, email); err != nil {
			return err
		}
		added, err = update(ctx, tx, added)
		return err
	})
	if err != nil {
		return q.Person{}, err
	}
	if confirm {
		if err := f.sendConfirmation(ctx, added.ID); err != nil {
			return q.Person{}, err
		}
	}
	return added, nil
}

// Change changes a person for this parent, the one asking as their login showed them.
func (f *People) Change(ctx context.Context, actor q.Person, id int64, patch Patch) (q.Person, error) {
	pinNeeded := apierr.New(http.StatusBadRequest, "pin_needed", nil)
	pinChecked := false
	if id == actor.ID && needsOwnPIN(actor, patch) {
		// A browser left logged in isn't enough to change the address (the way back in when the PIN is forgotten), to
		// give up one's parent role or to deactivate oneself
		if !given(patch.CurrentPIN) {
			return q.Person{}, pinNeeded
		}
		wrong := apierr.New(http.StatusUnauthorized, "wrong_pin", nil)
		if _, err := f.pins.Check(ctx, id, patch.CurrentPIN.Value, "", wrong); err != nil {
			return q.Person{}, err
		}
		pinChecked = true
	}
	var changed q.Person
	confirm, waits := false, false
	err := db.InTx(ctx, f.db, func(tx *q.Queries) error {
		p, err := changeable(ctx, tx, actor, id)
		if err != nil {
			return err
		}
		if id == actor.ID && !pinChecked && needsOwnPIN(p, patch) {
			// Another address, role or state since the request came
			return pinNeeded
		}
		// The address the form shows may be the one still waiting for confirmation: saving it again changes nothing
		waits = given(patch.Email) && address(column(patch.Email)) == p.EmailPending
		setEmail := patch.Email.Set && !waits

		var key *string
		if given(patch.Name) {
			name := pytext.NameKey(patch.Name.Value)
			key = &name
		}
		var email sql.NullString
		if setEmail {
			email = address(column(patch.Email))
		}
		if err := free(ctx, tx, key, email, id); err != nil {
			return err
		}
		if err := keepsAParent(ctx, tx, p, patch); err != nil {
			return err
		}
		if key != nil {
			p.Name, p.NameKey = pytext.Strip(patch.Name.Value), *key
		}
		if setEmail {
			if confirm, err = f.setAddress(ctx, tx, &p, email); err != nil {
				return err
			}
		}
		if given(patch.Role) {
			p.Role = patch.Role.Value
		}
		if given(patch.Active) && patch.Active.Value != p.Active {
			p.Active = patch.Active.Value
			// Deactivated: every app hears the logins are over; open reset links end too
			p.TokenVersion++
			if err := f.links.EndOpen(ctx, tx, links.PINReset, id); err != nil {
				return err
			}
		}
		if patch.Color.Set {
			p.Color = column(patch.Color)
		}
		if patch.Language.Set {
			p.Language = column(patch.Language)
		}
		changed, err = update(ctx, tx, p)
		return err
	})
	if err != nil {
		return q.Person{}, err
	}
	if waits {
		// ... but mails a new link when none works any more (the "link expired" message says to save the address again)
		open, err := f.links.HasOpen(ctx, links.EmailConfirm, id)
		if err != nil {
			return q.Person{}, err
		}
		confirm = !open
	}
	if confirm {
		if err := f.sendConfirmation(ctx, id); err != nil {
			return q.Person{}, err
		}
	}
	return changed, nil
}

// needsOwnPIN tells whether a person's change of themselves takes their PIN: another address, no longer a parent, or
// no longer active.
func needsOwnPIN(p q.Person, patch Patch) bool {
	return changesAddress(p, patch) || dropsParent(p, patch) || deactivates(p, patch)
}

// deactivates tells whether the patch makes an active person inactive.
func deactivates(p q.Person, patch Patch) bool {
	return p.Active && given(patch.Active) && !patch.Active.Value
}

// dropsParent tells whether the patch makes a parent something else.
func dropsParent(p q.Person, patch Patch) bool {
	return p.Role == Parent && given(patch.Role) && patch.Role.Value != Parent
}

// changesAddress tells whether the patch gives the person another address than the one they have or the one that waits.
func changesAddress(p q.Person, patch Patch) bool {
	email := address(column(patch.Email))
	return patch.Email.Set && email != p.Email && !(email.Valid && email == p.EmailPending)
}

// Delete removes someone who left the family for good, with their PIN, address, browsers, links and app access (privacy
// review 2026-11-07); their name and address are free again. Only once inactive, so the logins already ended and a slip
// of the finger can't remove someone in use. Never another parent. Each app keeps what it holds about the person
// (hidden, as for someone inactive) until it's deleted there.
func (f *People) Delete(ctx context.Context, actor q.Person, id int64) error {
	return db.InTx(ctx, f.db, func(tx *q.Queries) error {
		p, err := changeable(ctx, tx, actor, id)
		if err != nil {
			return err
		}
		if p.Active {
			return apierr.New(http.StatusConflict, "person_active", nil)
		}
		if err := tx.DeletePerson(ctx, id); err != nil {
			return fmt.Errorf("deleting a person: %w", err)
		}
		return nil
	})
}

// SetPIN gives a child a new PIN. One's own goes only with the old one (pins.Change) or a reset link.
func (f *People) SetPIN(ctx context.Context, actor q.Person, id int64, pin string) error {
	hash, err := f.pins.Hash(pin)
	if err != nil {
		return err
	}
	return db.InTx(ctx, f.db, func(tx *q.Queries) error {
		if _, err := changeable(ctx, tx, actor, id); err != nil {
			return err
		}
		if id == actor.ID {
			return apierr.New(http.StatusForbidden, "own_pin_needs_old_pin", nil)
		}
		if err := pins.SetNew(ctx, tx, id, hash); err != nil {
			return fmt.Errorf("storing a new PIN: %w", err)
		}
		return nil
	})
}

// ChangeLook is people's change of their own language, theme and colour; changed is false when all was so before.
func (f *People) ChangeLook(ctx context.Context, id int64, look Look) (p q.Person, changed bool, err error) {
	err = db.InTx(ctx, f.db, func(tx *q.Queries) error {
		p, err = tx.PersonByID(ctx, id)
		if errors.Is(err, sql.ErrNoRows) {
			// Deleted since the request came
			return notLoggedIn()
		}
		if err != nil {
			return fmt.Errorf("reading a person: %w", err)
		}
		before := p
		if look.Language.Set {
			p.Language = column(look.Language)
		}
		if look.Theme.Set {
			p.Theme = column(look.Theme)
		}
		if look.Color.Set {
			p.Color = column(look.Color)
		}
		if changed = p != before; !changed {
			return nil
		}
		p, err = update(ctx, tx, p)
		return err
	})
	return p, changed, err
}

func notLoggedIn() error { return apierr.New(http.StatusUnauthorized, "not_logged_in", nil) }

// stillParent looks at the one asking again: hashing or checking a PIN takes a while, and since the guards they may have
// been deactivated, logged out everywhere or given a new PIN, or be no parent any more. A plain "Log out" of this login
// meanwhile isn't noticed: the change was asked for before it.
func stillParent(ctx context.Context, tx *q.Queries, actor q.Person) error {
	now, err := tx.PersonByID(ctx, actor.ID)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return notLoggedIn()
	case err != nil:
		return fmt.Errorf("reading a person: %w", err)
	case !now.Active || now.TokenVersion != actor.TokenVersion:
		return notLoggedIn()
	case now.Role != Parent:
		return apierr.New(http.StatusForbidden, "parents_only", nil)
	}
	return nil
}

// CheckParent is stillParent for what other packages change for a parent, inside their transaction.
func CheckParent(ctx context.Context, tx *q.Queries, actor q.Person) error {
	return stillParent(ctx, tx, actor)
}

// changeable is the person as stored now, if this parent may change them.
func changeable(ctx context.Context, tx *q.Queries, actor q.Person, id int64) (q.Person, error) {
	if err := stillParent(ctx, tx, actor); err != nil {
		return q.Person{}, err
	}
	p, err := tx.PersonByID(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return q.Person{}, apierr.New(http.StatusNotFound, "person_not_found", nil)
	}
	if err != nil {
		return q.Person{}, fmt.Errorf("reading a person: %w", err)
	}
	if !MayChange(actor, p) {
		return q.Person{}, apierr.New(http.StatusForbidden, "other_parent", nil)
	}
	return p, nil
}

// free refuses a name (its key) or an address that somebody else than this person has.
func free(ctx context.Context, tx *q.Queries, nameKey *string, email sql.NullString, id int64) error {
	if nameKey != nil {
		taken, err := tx.NameTaken(ctx, q.NameTakenParams{NameKey: *nameKey, ID: id})
		if err != nil {
			return fmt.Errorf("looking for a name: %w", err)
		}
		if taken {
			return apierr.New(http.StatusConflict, "name_taken", nil)
		}
	}
	if !email.Valid {
		return nil
	}
	taken, err := tx.EmailTaken(ctx, q.EmailTakenParams{Email: email, ID: id})
	if err != nil {
		return fmt.Errorf("looking for an address: %w", err)
	}
	if taken {
		return apierr.New(http.StatusConflict, "email_taken", nil)
	}
	return nil
}

// keepsAParent refuses to make the last active parent a child or inactive. It shares the change's transaction: two
// parents making themselves children at once would otherwise both pass.
func keepsAParent(ctx context.Context, tx *q.Queries, p q.Person, patch Patch) error {
	role, active := p.Role, p.Active
	if given(patch.Role) {
		role = patch.Role.Value
	}
	if given(patch.Active) {
		active = patch.Active.Value
	}
	if p.Role != Parent || !p.Active || role == Parent && active {
		return nil
	}
	others, err := tx.OtherActiveParents(ctx, p.ID)
	if err != nil {
		return fmt.Errorf("counting the parents: %w", err)
	}
	if others == 0 {
		return apierr.New(http.StatusBadRequest, "last_parent", nil)
	}
	return nil
}

// update stores what people may change about a person.
func update(ctx context.Context, tx *q.Queries, p q.Person) (q.Person, error) {
	p, err := tx.UpdatePerson(ctx, q.UpdatePersonParams{
		Name: p.Name, NameKey: p.NameKey, Email: p.Email, EmailPending: p.EmailPending, Role: p.Role, Active: p.Active,
		Color: p.Color, Language: p.Language, Theme: p.Theme, TokenVersion: p.TokenVersion, ID: p.ID,
	})
	if err != nil {
		return q.Person{}, fmt.Errorf("changing a person: %w", err)
	}
	return p, nil
}

// activeNamed is the active person with this name, whatever its case; false without one.
func activeNamed(ctx context.Context, tx *q.Queries, name string) (q.Person, bool, error) {
	p, err := tx.PersonByNameKey(ctx, pytext.NameKey(name))
	if errors.Is(err, sql.ErrNoRows) {
		return q.Person{}, false, nil
	}
	if err != nil {
		return q.Person{}, false, fmt.Errorf("looking up a name: %w", err)
	}
	return p, p.Active, nil
}
