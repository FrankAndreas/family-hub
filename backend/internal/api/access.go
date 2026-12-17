package api

import (
	"context"
	"log/slog"
	"net/http"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humago"

	"github.com/frankandreas/family-hub/backend/internal/apierr"
	"github.com/frankandreas/family-hub/backend/internal/auth"
	"github.com/frankandreas/family-hub/backend/internal/db/q"
)

// access is who may use a route.
type access string

const (
	open    access = "open"    // anybody, also from outside
	atHome  access = "home"    // anybody at home, under the hub's own names (Settings.OwnHost)
	atWall  access = "wall"    // likewise, and under WALL_HOSTS
	person  access = "person"  // whoever is logged in
	manager access = "manager" // whoever is logged in at home, with the manage cookie
	parent  access = "parent"  // a parent, likewise

	// whoever is logged in; at home with the manage cookie, outside with the Cloudflare login alone
	managerOrOutside access = "manager-or-outside"

	// The two below have no guard: whose login counts depends on the app, so their handlers look (appLogin, gate)
	inApp       access = "app"  // whoever may use the app in the path, asked by the app with their login
	throughGate access = "gate" // likewise, asked by the gate in front of the app: answers in plain text
)

// accessKey is where an operation's metadata has its access, for the tests that go through all routes.
const accessKey = "access"

// register adds a route for those who may use it. Every route goes through it: a test fails for one that doesn't.
//
// A change that has begun is finished, also when the client hangs up: its handler's context doesn't end with the request.
func register[I, O any](s *server, who access, op huma.Operation, handler func(context.Context, *I) (*O, error)) {
	guards := s.Auth.Guards(s.api)
	switch who {
	case open, inApp, throughGate:
	case atHome:
		op.Middlewares = append(op.Middlewares, guards.RequireHome, s.requireOwnHost)
	case atWall:
		op.Middlewares = append(op.Middlewares, guards.RequireHome, s.requireOwnHost, s.requireWall)
	case person:
		op.Middlewares = append(op.Middlewares, guards.RequirePerson)
	case manager:
		op.Middlewares = append(op.Middlewares, guards.RequireManager)
	case parent:
		op.Middlewares = append(op.Middlewares, guards.RequireParent)
	case managerOrOutside:
		op.Middlewares = append(op.Middlewares, guards.RequireManagerOrOutside)
	default:
		panic("who may use " + op.Path + "?")
	}
	op.Metadata = map[string]any{accessKey: who}
	if op.Method != http.MethodGet {
		change := handler
		handler = func(ctx context.Context, in *I) (*O, error) { return change(context.WithoutCancel(ctx), in) }
	}
	huma.Register(s.api, op, handler)
}

type requestKey struct{}

// keepRequest lets the handlers read their request.
func keepRequest(ctx huma.Context, next func(huma.Context)) {
	r, _ := humago.Unwrap(ctx)
	next(huma.WithValue(ctx, requestKey{}, r))
}

// request is the HTTP request of a handler's context.
func request(ctx context.Context) *http.Request { return ctx.Value(requestKey{}).(*http.Request) }

// viewer is who is asking, on a route that needs a login.
func viewer(ctx context.Context) q.Person { return auth.Viewer(ctx) }

// requireOwnHost is for what answers at home without a login: only under the hub's own names (Settings.OwnHost), so a
// web page opened at home that points a name of its own at the hub (DNS rebinding) gets nothing. From outside the tunnel
// names the hub, and Cloudflare reaches only the names it routes, so there it isn't asked.
//
// Such a page can send a Cf-Connecting-Ip header of its own and so skip this check, which is harmless: the request then
// counts as from outside, where RequireHome (before this check) refuses every atHome and wall route. Only /api/config
// answers then, with the default language and whether mails are on.
func (s *server) requireOwnHost(ctx huma.Context, next func(huma.Context)) {
	if r, _ := humago.Unwrap(ctx); !auth.Outside(r) && !s.Settings.OwnHost(r.Host) {
		slog.Warn("Refused a request under a name that isn't the hub's (DNS rebinding?); "+
			"if it is the hub's, add it to ALLOWED_HOSTS", "host", r.Host, "path", r.URL.Path)
		apierr.Write(s.api, ctx, apierr.New(http.StatusBadRequest, "bad_host", nil))
		return
	}
	next(ctx)
}
