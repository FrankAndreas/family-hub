package api

import (
	"cmp"
	"context"
	"net/http"
	"slices"

	"github.com/danielgtaylor/huma/v2"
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

// AddTestRoutes adds a changing route of each access to New's handler, at /api/_test/<access>; it answers with the
// viewer's name.
func AddTestRoutes(h http.Handler) {
	type input struct {
		Body struct {
			Name string `json:"name"`
		}
	}
	type output struct{ Body string }
	for _, who := range []access{open, atHome, person, manager, parent} {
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
