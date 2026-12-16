package api

import (
	"database/sql"
	"slices"

	"github.com/danielgtaylor/huma/v2"

	"github.com/frankandreas/family-hub/backend/internal/config"
	"github.com/frankandreas/family-hub/backend/internal/db/q"
)

func init() {
	// "PIN" is not "pin": to Huma's validation a key in other letters is an unknown one
	huma.ValidateStrictCasing = true
}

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
		Language:       s.language(p),
		LanguageChosen: p.Language.Valid,
		Theme:          theme(p),
		AtHome:         true,
		CanEdit:        true,
	}
}

// language is the person's, or DEFAULT_LANGUAGE if they haven't picked one.
func (s *server) language(p q.Person) string {
	if p.Language.String != "" {
		return p.Language.String
	}
	return s.Settings.DefaultLanguage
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
