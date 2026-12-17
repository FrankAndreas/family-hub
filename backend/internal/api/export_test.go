package api

import (
	"cmp"
	"context"
	"net/http"
	"slices"

	"github.com/danielgtaylor/huma/v2"

	"github.com/frankandreas/family-hub/backend/internal/opt"
)

// Route is a route as the API itself lists it.
type Route struct {
	Method, Path string
	// Access is who may use it; "" for one that doesn't say.
	Access string
	// Body: it takes one.
	Body bool
}

// Routes are all routes of New's handler.
func Routes(h http.Handler) (routes []Route) {
	for path, item := range h.(*handler).api.OpenAPI().Paths {
		for _, op := range []*huma.Operation{
			item.Get, item.Put, item.Post, item.Delete, item.Options, item.Head, item.Patch, item.Trace,
		} {
			if op != nil {
				who, _ := op.Metadata[accessKey].(access)
				routes = append(routes, Route{op.Method, path, string(who), op.RequestBody != nil})
			}
		}
	}
	slices.SortFunc(routes, func(a, b Route) int {
		return cmp.Or(cmp.Compare(a.Path, b.Path), cmp.Compare(a.Method, b.Method))
	})
	return routes
}

// BodySchemas are the JSON bodies of all routes of New's handler, by route.
func BodySchemas(h http.Handler) (huma.Registry, map[string]*huma.Schema) {
	bodies := map[string]*huma.Schema{}
	for path, item := range h.(*handler).api.OpenAPI().Paths {
		for _, op := range []*huma.Operation{item.Put, item.Post, item.Delete, item.Patch} {
			if op != nil && bodySchema(op) != nil {
				bodies[op.Method+" "+path] = bodySchema(op)
			}
		}
	}
	return h.(*handler).api.OpenAPI().Components.Schemas, bodies
}

// KnownKeys is knownKeys.
var KnownKeys = knownKeys

// Deep has a property of every kind a body can have.
type Deep struct {
	DeepBase
	Task  string              `json:"task,omitempty"`
	One   *DeepItem           `json:"one,omitempty"`
	Many  []DeepItem          `json:"many,omitempty"`
	Named map[string]DeepItem `json:"named,omitempty"`
	Maybe opt.Of[DeepItem]    `json:"maybe,omitempty"`
}

type DeepBase struct {
	Base string `json:"base,omitempty"`
}

type DeepItem struct {
	Task string `json:"task,omitempty" maxLength:"5"`
	Size int64  `json:"size,omitempty"`
}

// AddDeepRoute adds a route that tells what it decoded, at POST /api/_test/deep.
func AddDeepRoute(h http.Handler, got *Deep) {
	type input struct{ Body Deep }
	register(h.(*handler).server, open, huma.Operation{
		OperationID: "test-deep", Method: http.MethodPost, Path: "/api/_test/deep", MaxBodyBytes: 2000,
	}, func(_ context.Context, in *input) (*struct{}, error) {
		*got = in.Body
		return nil, nil
	})
}

// AddTestRoutes adds a changing route of each access to New's handler, at /api/_test/<access>; it answers with the
// viewer's name.
func AddTestRoutes(h http.Handler) {
	type input struct {
		Body struct {
			Name string `json:"name"`
		}
	}
	type output struct{ Body string }
	for _, who := range []access{open, atHome, person, manager, parent, managerOrOutside} {
		register(h.(*handler).server, who, huma.Operation{
			OperationID: "test-" + string(who), Method: http.MethodPost, Path: "/api/_test/" + string(who),
		}, func(ctx context.Context, _ *input) (*output, error) {
			if who == open || who == atHome {
				return &output{}, nil
			}
			return &output{viewer(ctx).Name}, nil
		})
	}
}

// HeaderName is headerName.
var HeaderName = headerName
