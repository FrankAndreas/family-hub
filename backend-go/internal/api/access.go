package api

import (
	"context"
	"net/http"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humago"

	"github.com/frankandreas/family-hub/backend/internal/auth"
	"github.com/frankandreas/family-hub/backend/internal/db/q"
)

// access is who may use a route.
type access string

const (
	open    access = "open"    // anybody, also from outside
	atHome  access = "home"    // anybody at home
	person  access = "person"  // whoever is logged in
	manager access = "manager" // whoever is logged in at home, with the manage cookie
	parent  access = "parent"  // a parent, likewise
)

// accessKey is where an operation's metadata has its access, for the tests that go through all routes.
const accessKey = "access"

// register adds a route for those who may use it. Every route goes through it: a test fails for one that doesn't.
func register[I, O any](s *server, who access, op huma.Operation, handler func(context.Context, *I) (*O, error)) {
	guards := s.Auth.Guards(s.api)
	switch who {
	case open:
	case atHome:
		op.Middlewares = append(op.Middlewares, guards.RequireHome)
	case person:
		op.Middlewares = append(op.Middlewares, guards.RequirePerson)
	case manager:
		op.Middlewares = append(op.Middlewares, guards.RequireManager)
	case parent:
		op.Middlewares = append(op.Middlewares, guards.RequireParent)
	default:
		panic("who may use " + op.Path + "?")
	}
	op.Metadata = map[string]any{accessKey: who}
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
