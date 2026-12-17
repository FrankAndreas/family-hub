package api

import (
	"context"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"github.com/frankandreas/family-hub/backend/internal/family"
)

type personOutput struct{ Body PersonOut }

type peopleOutput struct{ Body []PersonOut }

type addPersonInput struct{ Body PersonIn }

type changePersonInput struct {
	ID   int64 `path:"person_id"`
	Body PersonPatch
}

type setPINInput struct {
	ID   int64 `path:"person_id"`
	Body PINIn
}

type personInput struct {
	ID int64 `path:"person_id"`
}

type deletedOutput struct {
	Body struct {
		Deleted int64 `json:"deleted"`
	}
}

// registerPeople adds the routes for managing the family's people (parents only, at home): adding them, their details,
// PINs and roles. One's own login and account are registerLogin's.
func (s *server) registerPeople() {
	register(s, parent, huma.Operation{
		OperationID: "list-people", Method: http.MethodGet, Path: "/api/people",
	}, func(ctx context.Context, _ *struct{}) (*peopleOutput, error) {
		people, err := s.people.List(ctx)
		if err != nil {
			return nil, err
		}
		out := &peopleOutput{Body: make([]PersonOut, 0, len(people))}
		for _, p := range people {
			one := s.personOut(p)
			one.CanEdit = family.MayChange(viewer(ctx), p)
			out.Body = append(out.Body, one)
		}
		return out, nil
	})

	register(s, parent, huma.Operation{
		OperationID: "add-person", Method: http.MethodPost, Path: "/api/people", DefaultStatus: http.StatusCreated,
	}, func(ctx context.Context, in *addPersonInput) (*personOutput, error) {
		role := family.Child
		if in.Body.Role.Set {
			role = in.Body.Role.Value
		}
		p, err := s.people.Add(ctx, viewer(ctx), family.NewPerson{
			Name: in.Body.Name, PIN: in.Body.PIN, Role: role,
			Email: in.Body.Email, Color: in.Body.Color, Language: in.Body.Language,
		})
		if err != nil {
			return nil, err
		}
		return &personOutput{s.personOut(p)}, nil
	})

	register(s, parent, huma.Operation{
		OperationID: "change-person", Method: http.MethodPatch, Path: "/api/people/{person_id}",
	}, func(ctx context.Context, in *changePersonInput) (*personOutput, error) {
		p, err := s.people.Change(ctx, viewer(ctx), in.ID, family.Patch(in.Body))
		if err != nil {
			return nil, err
		}
		return &personOutput{s.personOut(p)}, nil
	})

	register(s, parent, huma.Operation{
		OperationID: "delete-person", Method: http.MethodDelete, Path: "/api/people/{person_id}",
	}, func(ctx context.Context, in *personInput) (*deletedOutput, error) {
		if err := s.people.Delete(ctx, viewer(ctx), in.ID); err != nil {
			return nil, err
		}
		out := &deletedOutput{}
		out.Body.Deleted = in.ID
		return out, nil
	})

	register(s, parent, huma.Operation{
		OperationID: "set-pin", Method: http.MethodPut, Path: "/api/people/{person_id}/pin",
	}, func(ctx context.Context, in *setPINInput) (*okOutput, error) {
		if err := s.people.SetPIN(ctx, viewer(ctx), in.ID, in.Body.PIN); err != nil {
			return nil, err
		}
		return done(nil), nil
	})
}
