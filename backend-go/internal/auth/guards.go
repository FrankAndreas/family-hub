package auth

import (
	"context"
	"net/http"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humago"

	"github.com/frankandreas/family-hub/backend/internal/apierr"
	"github.com/frankandreas/family-hub/backend/internal/db/q"
	"github.com/frankandreas/family-hub/backend/internal/family"
)

const (
	// AppHeader is what the hub's own pages send with every change; another page on the family's domain can't make a
	// browser send it.
	AppHeader      = "X-Requested-With"
	AppHeaderValue = "hub"
)

// Guards are Huma middlewares that let only some people use a route. They answer before the body is looked at, so
// nobody learns from a 422 what a route they may not use would take.
type Guards struct {
	auth *Auth
	api  huma.API
}

// Guards are the guards of this API's routes.
func (a *Auth) Guards(api huma.API) Guards { return Guards{a, api} }

// RequireAppHeader is for the whole API: changes come from the hub's own pages only (security review 2026-10-30). The
// login cookie is SameSite=lax, so every page on the family's domain (any app at home) could otherwise make a browser
// send it with a change.
func (g Guards) RequireAppHeader(ctx huma.Context, next func(huma.Context)) {
	r, _ := humago.Unwrap(ctx)
	switch r.Method {
	case http.MethodGet, http.MethodHead, http.MethodOptions:
	default:
		if r.Header.Get(AppHeader) != AppHeaderValue {
			g.refuse(ctx, http.StatusForbidden, "csrf")
			return
		}
	}
	next(ctx)
}

// RequireHome is for what happens at home only, without a login: logging in.
func (g Guards) RequireHome(ctx huma.Context, next func(huma.Context)) {
	if r, _ := humago.Unwrap(ctx); Outside(r) {
		g.refuse(ctx, http.StatusForbidden, "login_at_home_only")
		return
	}
	next(ctx)
}

// RequirePerson lets in whoever is logged in, at home or outside; the handler gets them with Viewer.
func (g Guards) RequirePerson(ctx huma.Context, next func(huma.Context)) {
	r, _ := humago.Unwrap(ctx)
	p, ok, err := g.auth.Person(r, "")
	if err != nil {
		apierr.Write(g.api, ctx, err)
		return
	}
	if !ok {
		g.refuse(ctx, http.StatusUnauthorized, "not_logged_in")
		return
	}
	next(huma.WithValue(ctx, viewerKey{}, p))
}

// RequireManager is for whoever changes something in the hub: at home, with the manage cookie of this very login.
// Managing happens at home only: a parent's mailbox someone broke into gets past Cloudflare Access, but must not take
// over the family's accounts.
func (g Guards) RequireManager(ctx huma.Context, next func(huma.Context)) {
	g.RequirePerson(ctx, func(ctx huma.Context) {
		r, _ := humago.Unwrap(ctx)
		switch {
		case Outside(r):
			g.refuse(ctx, http.StatusForbidden, "manage_at_home_only")
		case !g.auth.manages(r, Viewer(ctx.Context())):
			g.refuse(ctx, http.StatusForbidden, "login_again")
		default:
			next(ctx)
		}
	})
}

// RequireManagerOrOutside is for one's own language, colour and theme: outside, the Cloudflare login is enough for them;
// at home, it takes the manage cookie.
func (g Guards) RequireManagerOrOutside(ctx huma.Context, next func(huma.Context)) {
	if r, _ := humago.Unwrap(ctx); Outside(r) {
		g.RequirePerson(ctx, next)
		return
	}
	g.RequireManager(ctx, next)
}

// RequireParent is for a parent, at home, with the manage cookie: every parent right is about managing the family.
func (g Guards) RequireParent(ctx huma.Context, next func(huma.Context)) {
	g.RequireManager(ctx, func(ctx huma.Context) {
		if Viewer(ctx.Context()).Role != family.Parent {
			g.refuse(ctx, http.StatusForbidden, "parents_only")
			return
		}
		next(ctx)
	})
}

func (g Guards) refuse(ctx huma.Context, status int, code string) {
	apierr.Write(g.api, ctx, apierr.New(status, code, nil))
}

type viewerKey struct{}

// Viewer is the person a guard let in. A route whose guard needs no login has none, and asking for them panics.
func Viewer(ctx context.Context) q.Person { return ctx.Value(viewerKey{}).(q.Person) }
