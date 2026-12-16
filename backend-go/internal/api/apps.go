package api

import (
	"context"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"github.com/frankandreas/family-hub/backend/internal/apierr"
	"github.com/frankandreas/family-hub/backend/internal/family"
)

type appInput struct {
	Key string `path:"key"`
}

type appPeopleOutput struct{ Body []AppPerson }

// registerApps adds what an app pulls from the hub: the people who may use it (spec 2026-10-30, part A). Asked with the
// login of whoever uses the app at that moment (as /api/session), so an app needs no password of its own. No PIN data,
// and e-mail addresses only for an app whose tile allows it, and only confirmed ones.
func (s *server) registerApps() {
	register(s, inApp, huma.Operation{
		OperationID: "app-people", Method: http.MethodGet, Path: "/api/apps/{key}/people",
	}, func(ctx context.Context, in *appInput) (*appPeopleOutput, error) {
		login, err := s.appLogin(ctx, in.Key)
		switch {
		case err != nil:
			return nil, err
		case !login.valid:
			return nil, apierr.New(http.StatusUnauthorized, "not_logged_in", nil)
		case !login.known:
			return nil, apierr.New(http.StatusNotFound, "app_not_found", nil)
		case !login.access:
			return nil, apierr.New(http.StatusForbidden, "no_access", nil)
		}
		people, err := family.PeopleOfApp(ctx, s.DB, login.tile.ID)
		if err != nil {
			return nil, err
		}
		out := &appPeopleOutput{Body: make([]AppPerson, 0, len(people))}
		for _, p := range people {
			out.Body = append(out.Body, s.appPerson(p, login.tile))
		}
		return out, nil
	})
}
