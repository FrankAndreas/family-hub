package api

import (
	"database/sql"
	"slices"

	"github.com/danielgtaylor/huma/v2"

	"github.com/frankandreas/family-hub/backend/internal/config"
	"github.com/frankandreas/family-hub/backend/internal/db/q"
	"github.com/frankandreas/family-hub/backend/internal/family"
	"github.com/frankandreas/family-hub/backend/internal/opt"
)

// LoginIn is a name and PIN typed on the login screen.
type LoginIn struct {
	Name string `json:"name" minLength:"1" maxLength:"50"`
	PIN  string `json:"pin" pattern:"^[0-9]{4}$"`
}

// OwnPINIn is a person's change of their own PIN.
type OwnPINIn struct {
	OldPIN string `json:"old_pin" pattern:"^[0-9]{4}$"`
	PIN    string `json:"pin" pattern:"^[0-9]{4}$"`
}

// PINIn is a new PIN a parent sets.
type PINIn struct {
	PIN string `json:"pin" pattern:"^[0-9]{4}$"`
}

// PINResetIn is who forgot their PIN.
type PINResetIn struct {
	Name string `json:"name" minLength:"1" maxLength:"50"`
}

// PINResetConfirmIn is a reset link's token and the new PIN.
type PINResetConfirmIn struct {
	Token string `json:"token" minLength:"1" maxLength:"100"`
	PIN   string `json:"pin" pattern:"^[0-9]{4}$"`
}

// EmailConfirmIn is a confirmation link's token.
type EmailConfirmIn struct {
	Token string `json:"token" minLength:"1" maxLength:"100"`
}

// The pattern of an address is enough to catch typos: Cloudflare Access is what checks the address really works. Go's \s
// is ASCII only, so it has the other white space, too.

// PersonIn is somebody new. Only the role may not be null.
type PersonIn struct {
	Name     string         `json:"name" minLength:"1" maxLength:"50"`
	PIN      string         `json:"pin" pattern:"^[0-9]{4}$"`
	Role     opt.Of[string] `json:"role,omitzero" enum:"PARENT,CHILD"`
	Email    *string        `json:"email,omitempty" nullable:"true" maxLength:"254" pattern:"^[^@\\s\\v\\x{85}\\p{Z}]+@[^@\\s\\v\\x{85}\\p{Z}]+\\.[^@\\s\\v\\x{85}\\p{Z}]+$"`
	Color    *string        `json:"color,omitempty" nullable:"true" pattern:"^#[0-9a-fA-F]{6}$"`
	Language *string        `json:"language,omitempty" nullable:"true" enum:"de,en"`
}

// Resolve (Huma calls it for every request) refuses the null that Huma lets through.
func (p *PersonIn) Resolve(_ huma.Context, prefix *huma.PathBuffer) []error {
	if p.Role.Null {
		return []error{&huma.ErrorDetail{Message: "may not be null", Location: prefix.With("role")}}
	}
	return nil
}

// PersonPatch is a family.Patch.
type PersonPatch struct {
	Name       opt.Of[string] `json:"name,omitzero" nullable:"true" minLength:"1" maxLength:"50"`
	CurrentPIN opt.Of[string] `json:"current_pin,omitzero" nullable:"true" pattern:"^[0-9]{4}$"`
	Role       opt.Of[string] `json:"role,omitzero" nullable:"true" enum:"PARENT,CHILD"`
	Active     opt.Of[bool]   `json:"active,omitzero" nullable:"true"`
	Email      opt.Of[string] `json:"email,omitzero" nullable:"true" maxLength:"254" pattern:"^[^@\\s\\v\\x{85}\\p{Z}]+@[^@\\s\\v\\x{85}\\p{Z}]+\\.[^@\\s\\v\\x{85}\\p{Z}]+$"`
	Color      opt.Of[string] `json:"color,omitzero" nullable:"true" pattern:"^#[0-9a-fA-F]{6}$"`
	Language   opt.Of[string] `json:"language,omitzero" nullable:"true" enum:"de,en"`
}

// MePatch is a family.Look.
type MePatch struct {
	Language opt.Of[string] `json:"language,omitzero" nullable:"true" enum:"de,en"`
	Theme    opt.Of[string] `json:"theme,omitzero" nullable:"true" enum:"aurora,light,pastel"`
	Color    opt.Of[string] `json:"color,omitzero" nullable:"true" pattern:"^#[0-9a-fA-F]{6}$"`
}

// PersonPublic is a person on the login screen.
type PersonPublic struct {
	Name  string  `json:"name"`
	Color *string `json:"color"`
}

// PersonOut is a person as the hub's own pages see them.
type PersonOut struct {
	ID    int64   `json:"id"`
	Name  string  `json:"name"`
	Email *string `json:"email"`
	// EmailPending is entered, waiting until the link mailed to it is opened.
	EmailPending *string `json:"email_pending"`
	Role         string  `json:"role"`
	Active       bool    `json:"active"`
	Color        *string `json:"color"`
	Language     string  `json:"language"`
	// LanguageChosen: the person picked the language themselves (else it is the default).
	LanguageChosen bool   `json:"language_chosen"`
	Theme          string `json:"theme"`
	// AtHome: managing people, PINs and apps happens at home only; the settings page says so outside.
	AtHome bool `json:"at_home"`
	// CanEdit: the parent asking may change this person (themselves and the children, never another parent).
	CanEdit bool `json:"can_edit"`
}

// personOut is the person as they see themselves at home; the callers change the rest.
func (s *server) personOut(p q.Person) PersonOut {
	return PersonOut{
		ID:             p.ID,
		Name:           p.Name,
		Email:          orNull(p.Email),
		EmailPending:   orNull(p.EmailPending),
		Role:           p.Role,
		Active:         p.Active,
		Color:          orNull(p.Color),
		Language:       family.Language(p, s.Settings),
		LanguageChosen: p.Language.Valid,
		Theme:          theme(p),
		AtHome:         true,
		CanEdit:        true,
	}
}

// theme is the person's, or the default if they haven't picked one (or it is no longer known).
func theme(p q.Person) string {
	if slices.Contains(config.Themes, p.Theme.String) {
		return p.Theme.String
	}
	return config.DefaultTheme
}

func orNull(s sql.NullString) *string {
	if !s.Valid {
		return nil
	}
	return &s.String
}
