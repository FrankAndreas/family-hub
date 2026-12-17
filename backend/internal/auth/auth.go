package auth

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"time"

	"github.com/frankandreas/family-hub/backend/internal/cloudflare"
	"github.com/frankandreas/family-hub/backend/internal/config"
	"github.com/frankandreas/family-hub/backend/internal/db"
	"github.com/frankandreas/family-hub/backend/internal/db/q"
	"github.com/frankandreas/family-hub/backend/internal/keys"
)

const (
	// TunnelHeader is on every request through the Cloudflare tunnel (Cloudflare sets it); the reverse proxy at home
	// doesn't send it. It alone tells home and outside apart.
	TunnelHeader = "Cf-Connecting-Ip"
	// CloudflareHeader has Cloudflare Access's token.
	CloudflareHeader = "Cf-Access-Jwt-Assertion"
)

// renewAfter: a login in use doesn't run out (functional review 2026-11-07). Once a day old, the hub's pages renew it,
// so only a month without opening the hub ends it.
const renewAfter = 24 * time.Hour

// renewHint: in its last week a hub login tells the app to send the browser through the hub once, which renews it
// (Renew): a login in use doesn't run out, also for someone who only ever opens an app (app integration review
// 2026-11-07).
const renewHint = 7 * 24 * time.Hour

// Auth says who is asking: at home the hub's own login (the cookies), outside Cloudflare Access. A request through the
// tunnel gets nothing for the hub's cookie, and one at home nothing for Cloudflare's token.
type Auth struct {
	// Cloudflare checks the tokens from outside.
	Cloudflare *cloudflare.Client

	db      *sql.DB
	tokens  *Tokens
	cookies Cookies
	now     func() time.Time
}

// New is the login of the people in this database, with tokens signed with this key.
func New(conn *sql.DB, key *keys.Key, s config.Settings, now func() time.Time) *Auth {
	return &Auth{
		Cloudflare: cloudflare.New(s.CFTeamDomain, s.CFAudience, now),
		db:         conn,
		tokens:     NewTokens(key, now),
		cookies:    Cookies{Domain: s.CookieDomain, Secure: s.CookieSecure},
		now:        now,
	}
}

// Outside tells whether the request came through the Cloudflare tunnel.
func Outside(r *http.Request) bool {
	_, there := r.Header[TunnelHeader]
	return there
}

// Person is who is asking, if anybody is logged in. From outside, audience is the app's own Access application; "" is
// any of the hub's. An error means that it can't be told, which is never "not logged in": see PersonForToken.
func (a *Auth) Person(r *http.Request, audience string) (q.Person, bool, error) {
	ctx := r.Context()
	if !Outside(r) {
		return a.PersonForToken(ctx, Cookie(r, SessionCookie))
	}
	// Cloudflare's keys may have to be fetched: before the database is asked, not while it is held
	email, ok := a.Cloudflare.Email(ctx, r.Header.Get(CloudflareHeader), audience)
	if !ok {
		return q.Person{}, false, nil
	}
	p, err := q.New(a.db).ActivePersonByEmail(ctx, sql.NullString{String: email, Valid: true})
	return found(ctx, p, err)
}

// PersonForToken is the person a session token names, if it is ours, not expired, not logged out, not ended everywhere
// and the person is active. An error is a database that can't be read. Callers pass it on as a 500: the apps keep a
// confirmed login for a while when the hub fails, but end it when they hear that it is invalid.
func (a *Auth) PersonForToken(ctx context.Context, token string) (q.Person, bool, error) {
	claims, ok := a.tokens.Claims(token, TypeSession)
	if !ok {
		return q.Person{}, false, nil
	}
	id, err := strconv.ParseInt(claims.Subject, 10, 64)
	if err != nil {
		return q.Person{}, false, nil
	}
	p, err := q.New(a.db).PersonOfLogin(ctx, q.PersonOfLoginParams{
		ID: id, TokenVersion: claims.Version, Jti: claims.JTI,
	})
	return found(ctx, p, err)
}

// found is what a query for one person says: the person, nobody, or that it failed.
func found(ctx context.Context, p q.Person, err error) (q.Person, bool, error) {
	switch {
	case err == nil:
		return p, true, nil
	case errors.Is(err, sql.ErrNoRows):
		return q.Person{}, false, nil
	case ctx.Err() != nil:
		// The request went away, whatever the driver calls that: no fault of the database, and not logged as one
		// (apierr)
		return q.Person{}, false, ctx.Err()
	}
	return q.Person{}, false, fmt.Errorf("looking up who is asking: %w", err)
}

// manages tells whether the request has the manage cookie of this very login of p, whom its session cookie names: the
// session cookie alone, which every app at home gets, manages nothing (spec 2026-10-30 hub hardening).
func (a *Auth) manages(r *http.Request, p q.Person) bool {
	session, ok := a.tokens.Claims(Cookie(r, SessionCookie), TypeSession)
	if !ok {
		return false
	}
	manage, ok := a.tokens.Claims(Cookie(r, a.cookies.Name(ManageCookie)), TypeManage)
	return ok && manage.SID == session.JTI && manage.Subject == strconv.FormatInt(p.ID, 10) &&
		manage.Version == p.TokenVersion
}

// LogIn gives the browser a new login of p: both cookies. w is the answer's header.
func (a *Auth) LogIn(w http.Header, p q.Person) error {
	session, manage, err := a.tokens.Issue(p.ID, p.TokenVersion, "")
	if err != nil {
		return err
	}
	setCookie(w, a.cookies.Session(session), a.cookies.Manage(manage), a.cookies.Retired(ManageCookie))
	return nil
}

// ClearLogin takes the login's cookies from the browser.
func (a *Auth) ClearLogin(w http.Header) {
	setCookie(w, a.cookies.Clear()...)
}

// KeepDevice gives the browser the secret by which it is known from now on, and deletes its old cookie.
func (a *Auth) KeepDevice(w http.Header, secret string) {
	setCookie(w, a.cookies.Device(secret), a.cookies.Retired(DeviceCookie))
}

// DeviceSecret is the secret by which the browser is known, "" without one. So is one that can't be sent back as it
// came: net/http leaves characters out of a cookie's value, and the browser would never be known by the rest.
func (a *Auth) DeviceSecret(r *http.Request) string {
	return a.deviceSecret(r, a.cookies.Name(DeviceCookie))
}

// OldDeviceSecret is the secret of the device cookie's name before it had HostPrefix (hub_device), "" without one and
// over plain http. Another app on the family's domain can set that name, so the hub takes it only for a browser the
// person logging in had already (pins.Pins.Knows). For browsers that come back from before 2026-12; to be removed
// with the old name, a year after (the cookie's lifetime).
func (a *Auth) OldDeviceSecret(r *http.Request) string {
	if !a.cookies.Secure {
		return ""
	}
	return a.deviceSecret(r, DeviceCookie)
}

func (a *Auth) deviceSecret(r *http.Request, name string) string {
	secret := Cookie(r, name)
	if a.cookies.Device(secret).Valid() != nil {
		return ""
	}
	return secret
}

// Renew gives a login at home that is at least renewAfter old its cookies again, valid for TokenLifetime from now. p is
// whom the session cookie names, checked by a guard. w is the answer's header.
func (a *Auth) Renew(r *http.Request, w http.Header, p q.Person) {
	if session, ok := a.atHome(r); ok && session.Expires.Sub(a.now()) <= TokenLifetime-renewAfter {
		a.reissue(r, w, p, session)
	}
}

// Reissue gives the login at home new cookies at once: Renew's second half, also for when a person changed their own
// look or language. The apps keep the hub's answer about a login for a minute, by its token; a new token makes each of
// them ask again, so the change shows at once.
func (a *Auth) Reissue(r *http.Request, w http.Header, p q.Person) {
	if session, ok := a.atHome(r); ok {
		a.reissue(r, w, p, session)
	}
}

// EndsSoon tells whether this session token is in its last week.
func (a *Auth) EndsSoon(token string) bool {
	claims, ok := a.tokens.Claims(token, TypeSession)
	return ok && claims.Expires.Sub(a.now()) < renewHint
}

// MarkRenewal notes in the browser that it was sent through the hub to renew its login. w is the answer's header.
func (a *Auth) MarkRenewal(w http.Header) {
	setCookie(w, a.cookies.RenewMarker(), a.cookies.Retired(RenewMarkerCookie))
}

// RenewalTried tells whether the browser has the mark of MarkRenewal. One under the old name doesn't count: another
// app on the family's domain could set it, to stop every renewal.
func (a *Auth) RenewalTried(r *http.Request) bool {
	return Cookie(r, a.cookies.Name(RenewMarkerCookie)) != ""
}

func (a *Auth) atHome(r *http.Request) (Claims, bool) {
	if Outside(r) {
		return Claims{}, false
	}
	return a.tokens.Claims(Cookie(r, SessionCookie), TypeSession)
}

// reissue keeps the login's id, so "Log out" ends it with every older copy. The manage cookie is renewed only when it
// belongs to this very login; without one the person still logs in again to manage.
func (a *Auth) reissue(r *http.Request, w http.Header, p q.Person, login Claims) {
	session, manage, err := a.tokens.Issue(p.ID, p.TokenVersion, login.JTI)
	if err != nil {
		// The login they have still counts
		slog.Error("A login can't be renewed", "error", err)
		return
	}
	setCookie(w, a.cookies.Session(session))
	old, ok := a.tokens.Claims(Cookie(r, a.cookies.Name(ManageCookie)), TypeManage)
	if ok && old.SID == login.JTI && old.Subject == login.Subject {
		setCookie(w, a.cookies.Manage(manage))
	}
}

// setCookie adds the cookies to the answer's header w; nil is none.
func setCookie(w http.Header, cookies ...*http.Cookie) {
	for _, c := range cookies {
		if c != nil {
			w.Add("Set-Cookie", c.String())
		}
	}
}

// endedFor is how long an ended login is remembered. Renewed copies of it run out later than the token that was shown at
// the logout (which the Python backend went by), but none later than TokenLifetime from then; the hour is for a renewal
// that was running at that moment.
const endedFor = TokenLifetime + time.Hour

// EndLogin is "Log out": the login of this session token is none any more, with every copy of it, here or in any app.
// Ended logins of which no copy can count any more are dropped.
func (a *Auth) EndLogin(ctx context.Context, token string) error {
	claims, ok := a.tokens.Claims(token, TypeSession)
	now := a.now()
	return db.InTx(ctx, a.db, func(tx *q.Queries) error {
		if err := tx.DropEndedLogins(ctx, db.Time{Time: now}); err != nil || !ok {
			return err
		}
		return tx.EndLogin(ctx, q.EndLoginParams{Jti: claims.JTI, ExpiresAt: db.Time{Time: now.Add(endedFor)}})
	})
}
