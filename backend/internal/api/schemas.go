package api

import (
	"database/sql"
	"slices"

	"github.com/danielgtaylor/huma/v2"

	"github.com/frankandreas/family-hub/backend/internal/config"
	"github.com/frankandreas/family-hub/backend/internal/db"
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

// The address pattern below stands in four tags (struct tags can't share a constant): TileIn's and TilePatch's local and
// remote address. Change them all together.
// An app's address is https only; http only for a development server on this machine. Its key is lowercase letters, digits
// and dashes, starting with a letter. Its audience is Cloudflare Access's Application Audience (AUD) tag.

// TileIn is an app to add. Without an outside address it is reachable at home only; only an app that uses the family
// login has a key, and people who may use it.
type TileIn struct {
	Name       string          `json:"name" minLength:"1" maxLength:"50"`
	Icon       opt.Of[string]  `json:"icon,omitzero" maxLength:"16"`
	LocalURL   string          `json:"local_url" maxLength:"300" pattern:"^(https://[^\\s\\v\\x{85}\\p{Z}/]+(/[^\\s\\v\\x{85}\\p{Z}]*)?|http://(localhost|127\\.0\\.0\\.1)(:\\d+)?(/[^\\s\\v\\x{85}\\p{Z}]*)?)$"`
	RemoteURL  *string         `json:"remote_url,omitempty" nullable:"true" maxLength:"300" pattern:"^(https://[^\\s\\v\\x{85}\\p{Z}/]+(/[^\\s\\v\\x{85}\\p{Z}]*)?|http://(localhost|127\\.0\\.0\\.1)(:\\d+)?(/[^\\s\\v\\x{85}\\p{Z}]*)?)$"`
	AppKey     *string         `json:"app_key,omitempty" nullable:"true" pattern:"^[a-z][a-z0-9-]{1,19}$"`
	People     opt.Of[[]int64] `json:"people,omitzero"`
	ShareEmail opt.Of[bool]    `json:"share_email,omitzero"`
	CFAudience *string         `json:"cf_audience,omitempty" nullable:"true" pattern:"^[0-9a-f]{64}$"`
}

// Resolve refuses the nulls that Huma lets through, as PersonIn's.
func (t *TileIn) Resolve(_ huma.Context, prefix *huma.PathBuffer) (errs []error) {
	for _, field := range []struct {
		name string
		null bool
	}{{"icon", t.Icon.Null}, {"people", t.People.Null}, {"share_email", t.ShareEmail.Null}} {
		if field.null {
			errs = append(errs, &huma.ErrorDetail{Message: "may not be null", Location: prefix.With(field.name)})
		}
	}
	return errs
}

// TilePatch is a family.TilePatch.
type TilePatch struct {
	Name       opt.Of[string]  `json:"name,omitzero" nullable:"true" minLength:"1" maxLength:"50"`
	Icon       opt.Of[string]  `json:"icon,omitzero" nullable:"true" maxLength:"16"`
	LocalURL   opt.Of[string]  `json:"local_url,omitzero" nullable:"true" maxLength:"300" pattern:"^(https://[^\\s\\v\\x{85}\\p{Z}/]+(/[^\\s\\v\\x{85}\\p{Z}]*)?|http://(localhost|127\\.0\\.0\\.1)(:\\d+)?(/[^\\s\\v\\x{85}\\p{Z}]*)?)$"`
	RemoteURL  opt.Of[string]  `json:"remote_url,omitzero" nullable:"true" maxLength:"300" pattern:"^(https://[^\\s\\v\\x{85}\\p{Z}/]+(/[^\\s\\v\\x{85}\\p{Z}]*)?|http://(localhost|127\\.0\\.0\\.1)(:\\d+)?(/[^\\s\\v\\x{85}\\p{Z}]*)?)$"`
	AppKey     opt.Of[string]  `json:"app_key,omitzero" nullable:"true" pattern:"^[a-z][a-z0-9-]{1,19}$"`
	People     opt.Of[[]int64] `json:"people,omitzero" nullable:"true"`
	ShareEmail opt.Of[bool]    `json:"share_email,omitzero" nullable:"true"`
	CFAudience opt.Of[string]  `json:"cf_audience,omitzero" nullable:"true" pattern:"^[0-9a-f]{64}$"`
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

// TileLink is a tile on the start page, with the address for where one is (home or outside).
type TileLink struct {
	ID       int64  `json:"id"`
	Name     string `json:"name"`
	Icon     string `json:"icon"`
	URL      string `json:"url"`
	HomeOnly bool   `json:"home_only"`
}

// TileUsage is when a person used an app.
type TileUsage struct {
	PersonID    int64  `json:"person_id"`
	FirstUsedAt string `json:"first_used_at"`
	LastUsedAt  string `json:"last_used_at"`
}

// TileOut is an app on the settings page, for the parent asking.
type TileOut struct {
	ID         int64   `json:"id"`
	Name       string  `json:"name"`
	Icon       string  `json:"icon"`
	LocalURL   string  `json:"local_url"`
	RemoteURL  *string `json:"remote_url"`
	Position   int64   `json:"position"`
	AppKey     *string `json:"app_key"`
	People     []int64 `json:"people"`
	ShareEmail bool    `json:"share_email"`
	CFAudience *string `json:"cf_audience"`
	// Usage is who used the app under its current key, and when.
	Usage []TileUsage `json:"usage"`
	// LockedPeople is family.Tile.Locked: the page shows what the parent can't change, without rules of its own.
	LockedPeople []int64 `json:"locked_people"`
}

func tileOut(t family.Tile, actor q.Person) TileOut {
	out := TileOut{
		ID:           t.ID,
		Name:         t.Name,
		Icon:         t.Icon,
		LocalURL:     t.LocalUrl,
		RemoteURL:    orNull(t.RemoteUrl),
		Position:     t.Position,
		AppKey:       orNull(t.AppKey),
		People:       []int64{},
		ShareEmail:   t.ShareEmail,
		CFAudience:   orNull(t.CfAudience),
		Usage:        []TileUsage{},
		LockedPeople: t.Locked(actor),
	}
	for _, a := range t.Access {
		out.People = append(out.People, a.PersonID)
		if a.FirstUsedAt.Valid {
			out.Usage = append(out.Usage, TileUsage{a.PersonID, toTheSecond(a.FirstUsedAt), toTheSecond(a.LastUsedAt)})
		}
	}
	return out
}

func toTheSecond(t db.NullTime) string { return t.V.UTC().Format("2006-01-02T15:04:05Z") }

// What the apps get (README "For apps"): the same person for /api/session and /api/apps/<key>/people

// AppPerson is a person as an app sees them.
type AppPerson struct {
	ID       int64   `json:"id"`
	Name     string  `json:"name"`
	Role     string  `json:"role"`
	Color    *string `json:"color"`
	Language string  `json:"language"`
	Theme    string  `json:"theme"`
	// Email is the confirmed address, only for an app whose tile allows it. nil leaves it out; a person without one has
	// a pointer to nil, which is null.
	Email **string `json:"email,omitempty"`
}

// SessionOut is whether a login still counts. Access is there when the app named a key; Renew with a valid login: true
// in a hub login's last week (send the browser through the hub once, which renews it).
type SessionOut struct {
	Valid  bool       `json:"valid"`
	Person *AppPerson `json:"person"`
	Access *bool      `json:"access,omitempty"`
	Renew  *bool      `json:"renew,omitempty"`
}

// appPerson is the person as the app with this tile sees them (the zero tile: no known app). Without the address unless
// the tile shares it, also the person's own: every app would learn each address as its owner logs in.
func (s *server) appPerson(p q.Person, tile q.Tile) AppPerson {
	out := AppPerson{
		ID:       p.ID,
		Name:     p.Name,
		Role:     p.Role,
		Color:    orNull(p.Color),
		Language: family.Language(p, s.Settings),
		Theme:    theme(p),
	}
	if tile.ShareEmail {
		email := orNull(p.Email)
		out.Email = &email
	}
	return out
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
