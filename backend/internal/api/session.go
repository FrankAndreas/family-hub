package api

import (
	"context"
	"net/http"
	"net/url"
	"strings"

	"github.com/danielgtaylor/huma/v2"

	"github.com/frankandreas/family-hub/backend/internal/auth"
	"github.com/frankandreas/family-hub/backend/internal/db/q"
	"github.com/frankandreas/family-hub/backend/internal/family"
)

type sessionOutput struct{ Body SessionOut }

// registerSession adds what the apps ask to honour "log out everywhere", a new PIN and deactivated people: whether a
// login still counts, and with ?app=<key> whether the person may use that app. `valid` stays about the login, so an app
// can tell "not logged in" (send to the hub) from "no access" (say so) without a loop.
func (s *server) registerSession() {
	register(s, open, huma.Operation{
		OperationID: "session", Method: http.MethodGet, Path: "/api/session",
	}, func(ctx context.Context, _ *struct{}) (*sessionOutput, error) {
		key, named := appParam(request(ctx).URL.RawQuery)
		login, err := s.appLogin(ctx, key)
		if err != nil {
			return nil, err
		}
		if !login.valid {
			return &sessionOutput{}, nil
		}
		person := s.appPerson(login.person, login.tile)
		out := &sessionOutput{SessionOut{Valid: true, Person: &person, Renew: &login.renew}}
		if named {
			out.Body.Access = &login.access
		}
		return out, nil
	})
}

// appLogin is who an app asks about, and the app itself.
type appLogin struct {
	person q.Person
	valid  bool // the login counts; without it person is nobody
	tile   q.Tile
	known  bool // there is an app with this key; without it tile is none
	access bool // the person may use the app
	renew  bool // a hub login at home in its last week
}

// appLogin reads the login as an app passes it on: at home the hub login (Bearer), from outside Cloudflare's token, as
// Cloudflare sent it; without a Bearer the browser's own login. A Cloudflare token for an app whose tile names its Access
// application counts only when made for that application (hub#12). An error is a database that can't be read, never "not
// logged in" or "no access": the apps keep a confirmed login when the hub fails, but end it when told so.
//
// From outside the Bearer counts for nothing: a hub token there may be a stolen home cookie, which the app passed on
// (apps pass Cf-Connecting-Ip on with it; see README "For apps").
func (s *server) appLogin(ctx context.Context, key string) (login appLogin, err error) {
	if key != "" {
		if login.tile, login.known, err = family.AppByKey(ctx, s.DB, key); err != nil {
			return appLogin{}, err
		}
	}
	r := request(ctx)
	if token := bearer(r); token != "" && !auth.Outside(r) {
		login.person, login.valid, err = s.Auth.PersonForToken(ctx, token)
		login.renew = login.valid && s.Auth.EndsSoon(token)
	} else {
		login.person, login.valid, err = s.Auth.Person(r, login.tile.CfAudience.String)
	}
	if err != nil {
		return appLogin{}, err
	}
	if login.valid && login.known {
		if login.access, err = family.UseApp(ctx, s.DB, login.tile.ID, login.person.ID, s.Now()); err != nil {
			return appLogin{}, err
		}
	}
	return login, nil
}

// bearer is the request's Bearer token, "" without one (another scheme, or nothing after it), as FastAPI's HTTPBearer
// reads it.
func bearer(r *http.Request) string {
	scheme, token, _ := strings.Cut(r.Header.Get("Authorization"), " ")
	if !strings.EqualFold(scheme, "bearer") {
		return ""
	}
	return strings.TrimSpace(token)
}

// appParam is the query's app, and whether it names one at all: also an empty one is asked about. Of two the last counts,
// as in the Python backend, while Go's Query takes the first, and leaves out what it can't read.
func appParam(query string) (key string, named bool) {
	for part := range strings.SplitSeq(query, "&") {
		name, value, _ := strings.Cut(part, "=")
		if name, err := url.QueryUnescape(name); err != nil || name != "app" {
			continue
		}
		key, named = value, true
		if text, err := url.QueryUnescape(value); err == nil {
			key = text
		}
	}
	return key, named
}
