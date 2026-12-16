package api

import (
	"context"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"github.com/frankandreas/family-hub/backend/internal/auth"
	"github.com/frankandreas/family-hub/backend/internal/db/q"
)

type configOutput struct {
	Body struct {
		DefaultLanguage string `json:"default_language"`
		Mails           bool   `json:"mails"`
	}
}

type publicPeopleOutput struct {
	Body []PersonPublic
}

// meOutput is the person asking, with the cookies of a login that was renewed.
type meOutput struct {
	SetCookie []string `header:"Set-Cookie"`
	Body      PersonOut
}

type jwksOutput struct {
	Body map[string]any
}

// registerLogin adds the routes about one's own login and account.
func (s *server) registerLogin() {
	// What the pages need before anyone is logged in: the language for browsers that speak neither, and whether the hub
	// sends mails (a forgotten PIN, confirming an address)
	register(s, open, huma.Operation{
		OperationID: "public-config", Method: http.MethodGet, Path: "/api/config",
	}, func(context.Context, *struct{}) (*configOutput, error) {
		out := &configOutput{}
		out.Body.DefaultLanguage, out.Body.Mails = s.Settings.DefaultLanguage, s.Settings.MailConfigured()
		return out, nil
	})

	// Names and colours for the login screen at home
	register(s, atHome, huma.Operation{
		OperationID: "public-people", Method: http.MethodGet, Path: "/api/people/public",
	}, func(ctx context.Context, _ *struct{}) (*publicPeopleOutput, error) {
		people, err := q.New(s.DB).ActivePeople(ctx)
		if err != nil {
			return nil, err
		}
		out := &publicPeopleOutput{Body: make([]PersonPublic, 0, len(people))}
		for _, p := range people {
			out.Body = append(out.Body, PersonPublic{Name: p.Name, Color: orNull(p.Color)})
		}
		return out, nil
	})

	// Who is logged in. The hub's page asks this whenever it opens, so here a login in use is renewed
	register(s, person, huma.Operation{
		OperationID: "me", Method: http.MethodGet, Path: "/api/me",
	}, func(ctx context.Context, _ *struct{}) (*meOutput, error) {
		r, p, header := request(ctx), viewer(ctx), http.Header{}
		s.Auth.Renew(r, header, p)
		out := &meOutput{SetCookie: header["Set-Cookie"], Body: s.personOut(p)}
		out.Body.AtHome = !auth.Outside(r)
		return out, nil
	})
}

// registerKeys adds the public key with which the apps check a hub login, under both its addresses.
func (s *server) registerKeys() {
	for id, path := range map[string]string{"keys": "/api/keys", "jwks": "/.well-known/jwks.json"} {
		register(s, open, huma.Operation{
			OperationID: id, Method: http.MethodGet, Path: path,
		}, func(context.Context, *struct{}) (*jwksOutput, error) {
			return &jwksOutput{Body: s.Key.JWKS()}, nil
		})
	}
}
