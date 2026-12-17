package api

import (
	"cmp"
	"context"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"github.com/frankandreas/family-hub/backend/internal/apierr"
	"github.com/frankandreas/family-hub/backend/internal/auth"
	"github.com/frankandreas/family-hub/backend/internal/db/q"
	"github.com/frankandreas/family-hub/backend/internal/family"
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

type loginInput struct{ Body LoginIn }

type ownPINInput struct{ Body OwnPINIn }

type changeMeInput struct{ Body MePatch }

type pinResetInput struct{ Body PINResetIn }

type pinResetConfirmInput struct{ Body PINResetConfirmIn }

type emailConfirmInput struct{ Body EmailConfirmIn }

// okOutput is a change that is done, with the cookies it sets or clears.
type okOutput struct {
	SetCookie []string `header:"Set-Cookie"`
	Body      struct {
		OK bool `json:"ok"`
	}
}

func done(header http.Header) *okOutput {
	out := &okOutput{SetCookie: header["Set-Cookie"]}
	out.Body.OK = true
	return out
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
		// From outside too, but at home only under the hub's names, as the login screen
		Middlewares: huma.Middlewares{s.requireOwnHost},
	}, func(context.Context, *struct{}) (*configOutput, error) {
		out := &configOutput{}
		out.Body.DefaultLanguage, out.Body.Mails = s.Settings.DefaultLanguage, s.Mailer.Configured()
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

	register(s, atHome, huma.Operation{
		OperationID: "login", Method: http.MethodPost, Path: "/api/login",
	}, func(ctx context.Context, in *loginInput) (*meOutput, error) {
		r, header := request(ctx), http.Header{}
		device, old := s.Auth.DeviceSecret(r), ""
		if device == "" {
			old = s.Auth.OldDeviceSecret(r)
		}
		p, err := s.Pins.Authenticate(ctx, in.Body.Name, in.Body.PIN, cmp.Or(device, old))
		if err != nil {
			return nil, err
		}
		if old != "" {
			// Under the old name another app at home may have planted it: only a browser the person had is taken
			known, err := s.Pins.Knows(ctx, p.ID, old)
			if err != nil {
				return nil, err
			}
			if known {
				device = old
			}
		}
		if device, err = s.Pins.RememberDevice(ctx, p.ID, device); err != nil {
			return nil, err
		}
		s.Auth.KeepDevice(header, device)
		// With the version the person had when the PIN was found correct: a PIN changed since ends this login, too
		if err := s.Auth.LogIn(header, p); err != nil {
			return nil, err
		}
		return &meOutput{SetCookie: header["Set-Cookie"], Body: s.personOut(p)}, nil
	})

	// Ends this login, in the hub and in every app (they ask /api/session); other devices stay logged in
	register(s, open, huma.Operation{
		OperationID: "logout", Method: http.MethodPost, Path: "/api/logout",
	}, func(ctx context.Context, _ *struct{}) (*okOutput, error) {
		if err := s.Auth.EndLogin(ctx, auth.Cookie(request(ctx), auth.SessionCookie)); err != nil {
			return nil, err
		}
		header := http.Header{}
		s.Auth.ClearLogin(header)
		return done(header), nil
	})

	// Ends every login of this person, on every device and in every app
	register(s, person, huma.Operation{
		OperationID: "logout-everywhere", Method: http.MethodPost, Path: "/api/logout-everywhere",
	}, func(ctx context.Context, _ *struct{}) (*okOutput, error) {
		if err := q.New(s.DB).EndLogins(ctx, viewer(ctx).ID); err != nil {
			return nil, err
		}
		header := http.Header{}
		s.Auth.ClearLogin(header)
		return done(header), nil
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

	register(s, managerOrOutside, huma.Operation{
		OperationID: "change-me", Method: http.MethodPatch, Path: "/api/me",
	}, func(ctx context.Context, in *changeMeInput) (*meOutput, error) {
		r, header := request(ctx), http.Header{}
		p, changed, err := s.people.ChangeLook(ctx, viewer(ctx).ID, family.Look(in.Body))
		if err != nil {
			return nil, err
		}
		if changed {
			// The apps show it at once, not after their kept answer about this login expires. With the version of the login
			// that asked: one ended everywhere meanwhile stays ended
			p.TokenVersion = viewer(ctx).TokenVersion
			s.Auth.Reissue(r, header, p)
		}
		out := &meOutput{SetCookie: header["Set-Cookie"], Body: s.personOut(p)}
		out.Body.AtHome = !auth.Outside(r)
		return out, nil
	})

	register(s, manager, huma.Operation{
		OperationID: "set-own-pin", Method: http.MethodPut, Path: "/api/me/pin",
	}, func(ctx context.Context, in *ownPINInput) (*okOutput, error) {
		wrong := apierr.New(http.StatusUnauthorized, "wrong_pin", nil)
		// Counts toward the lock like a login, from any browser: a session alone doesn't let anyone try PINs
		p, err := s.Pins.Check(ctx, viewer(ctx).ID, in.Body.OldPIN, "", wrong)
		if err != nil {
			return nil, err
		}
		if p, err = s.Pins.Change(ctx, p, in.Body.PIN, wrong); err != nil {
			return nil, err
		}
		// Other devices are logged out; this one stays
		header := http.Header{}
		if err := s.Auth.LogIn(header, p); err != nil {
			return nil, err
		}
		return done(header), nil
	})

	// Forgot PIN: a link to the person's address, if any. The same answer whatever the case
	register(s, atHome, huma.Operation{
		OperationID: "ask-pin-reset", Method: http.MethodPost, Path: "/api/pin-reset",
	}, func(ctx context.Context, in *pinResetInput) (*okOutput, error) {
		if err := s.people.RequestReset(ctx, in.Body.Name); err != nil {
			return nil, err
		}
		return done(nil), nil
	})

	register(s, atHome, huma.Operation{
		OperationID: "confirm-pin-reset", Method: http.MethodPost, Path: "/api/pin-reset/confirm",
	}, func(ctx context.Context, in *pinResetConfirmInput) (*okOutput, error) {
		if err := s.people.ConfirmReset(ctx, in.Body.Token, in.Body.PIN); err != nil {
			return nil, err
		}
		return done(nil), nil
	})

	// The link mailed to a new address: from now on it is the person's address
	register(s, atHome, huma.Operation{
		OperationID: "confirm-email", Method: http.MethodPost, Path: "/api/email-confirm",
	}, func(ctx context.Context, in *emailConfirmInput) (*okOutput, error) {
		if err := s.people.ConfirmAddress(ctx, in.Body.Token); err != nil {
			return nil, err
		}
		return done(nil), nil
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
