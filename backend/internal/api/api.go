// Package api builds the HTTP handler: the hub's routes, served with Huma on net/http.
package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"log/slog"
	"net/http"
	"path"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humago"

	"github.com/frankandreas/family-hub/backend/internal/apierr"
	"github.com/frankandreas/family-hub/backend/internal/auth"
	"github.com/frankandreas/family-hub/backend/internal/config"
	"github.com/frankandreas/family-hub/backend/internal/family"
	"github.com/frankandreas/family-hub/backend/internal/keys"
	"github.com/frankandreas/family-hub/backend/internal/mailer"
	"github.com/frankandreas/family-hub/backend/internal/pins"
	"github.com/frankandreas/family-hub/backend/internal/wall"
)

// Deps is what the handlers need. Its fields come with the parts that use them.
type Deps struct {
	DB       *sql.DB
	Settings config.Settings
	// Key signs the logins.
	Key *keys.Key
	// Auth says who is asking (nil: a new one of the fields above).
	Auth *auth.Auth
	// Pins checks the PINs (nil: a new one, at the real cost).
	Pins *pins.Pins
	// Mailer sends the mails (nil: a new one of the settings).
	Mailer *mailer.Mailer
	// Weather, Events, Today and Photos are what the wall shows (nil: new ones of the settings).
	Weather *wall.Weather
	Events  *wall.Events
	Today   *wall.Today
	Photos  *wall.Photos
	// Now is the clock of the hub's rules (nil: the real one); tests fix it.
	Now func() time.Time
}

type server struct {
	Deps
	api    huma.API
	people *family.People
	tiles  *family.Tiles
}

// handler is what New returns; the tests read the routes from its server.
type handler struct {
	http.Handler
	*server
}

// New returns the API handler.
func New(deps Deps) http.Handler {
	if deps.Now == nil {
		deps.Now = time.Now
	}
	if deps.Auth == nil {
		deps.Auth = auth.New(deps.DB, deps.Key, deps.Settings, deps.Now)
	}
	if deps.Pins == nil {
		deps.Pins = pins.New(deps.DB, deps.Now, pins.Cost)
	}
	if deps.Mailer == nil {
		deps.Mailer = mailer.New(deps.Settings)
	}
	if deps.Weather == nil {
		deps.Weather = wall.NewWeather()
	}
	if deps.Events == nil {
		deps.Events = wall.NewEvents(deps.Settings.PlannerURL)
	}
	if deps.Today == nil {
		deps.Today = wall.NewToday(deps.Settings.ChoresURL, deps.Settings.MealsURL, deps.Settings.WallKey)
	}
	if deps.Photos == nil {
		deps.Photos = wall.NewPhotos(deps.Settings.PhotoDir, deps.Settings.DataDir)
	}
	mux := http.NewServeMux()
	s := &server{
		Deps: deps, api: humago.New(mux, newConfig()),
		people: family.New(deps.DB, deps.Settings, deps.Pins, deps.Mailer, deps.Now),
		tiles:  family.NewTiles(deps.DB),
	}
	s.api.UseMiddleware(s.Auth.Guards(s.api).RequireAppHeader, keepRequest, s.onlyKnownKeys)
	s.registerHealth()
	s.registerLogin()
	s.registerPeople()
	s.registerKeys()
	s.registerTiles()
	s.registerSession()
	s.registerWall()
	s.registerApps()
	s.registerGate()
	return &handler{unrouted(mux), s}
}

func newConfig() huma.Config {
	cfg := huma.DefaultConfig("family-hub API", "0.1.0")
	// Nothing uses the API's document: it isn't published
	cfg.OpenAPIPath, cfg.DocsPath, cfg.SchemasPath = "", "", ""
	// No "$schema" property in response bodies: the answers are plain JSON
	cfg.CreateHooks = nil
	return cfg
}

type healthOutput struct {
	Status int
	Body   map[string]string
}

// registerHealth adds /health, for Docker's health check and the update script: the backend answers and can read its
// database.
func (s *server) registerHealth() {
	register(s, open, huma.Operation{
		OperationID: "health",
		Method:      http.MethodGet,
		Path:        "/health",
	}, func(ctx context.Context, _ *struct{}) (*healthOutput, error) {
		if _, err := s.DB.ExecContext(ctx, "SELECT 1 FROM people LIMIT 1"); err != nil {
			slog.Error("Health check: the database can't be read", "error", err)
			return &healthOutput{http.StatusServiceUnavailable, map[string]string{"status": "database unreadable"}}, nil
		}
		return &healthOutput{http.StatusOK, map[string]string{"status": "ok"}}, nil
	})
}

// unrouted answers what no route of mux takes (404, 405) in the API's shape, not in the mux's plain text. GET routes
// don't take HEAD, which the mux would let them.
func unrouted(mux *http.ServeMux) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !isClean(r.URL.EscapedPath()) {
			// The mux would redirect to the cleaner path
			notRouted(w, http.StatusNotFound)
			return
		}
		handler, pattern := mux.Handler(r)
		if pattern != "" && !(r.Method == http.MethodHead && strings.HasPrefix(pattern, "GET ")) {
			mux.ServeHTTP(w, r)
			return
		}
		// The mux's own answer tells which of the two it is, and the methods there are
		own := &discarded{header: http.Header{}, status: http.StatusMethodNotAllowed}
		if pattern == "" {
			handler.ServeHTTP(own, r)
		} else {
			own.header.Set("Allow", http.MethodGet)
		}
		if allow := own.header.Get("Allow"); allow != "" {
			w.Header().Set("Allow", strings.Replace(allow, "GET, HEAD", "GET", 1))
		}
		notRouted(w, own.status)
	})
}

func notRouted(w http.ResponseWriter, status int) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(apierr.New(status, http.StatusText(status), nil))
}

// isClean tells whether the mux takes the path as it is: no "//", "." or ".." in it.
func isClean(p string) bool {
	return strings.TrimSuffix(p, "/") == strings.TrimSuffix(path.Clean("/"+p), "/")
}

// discarded is an answer nobody gets: only its status and headers are kept.
type discarded struct {
	header http.Header
	status int
}

func (d *discarded) Header() http.Header         { return d.header }
func (d *discarded) Write(b []byte) (int, error) { return len(b), nil }
func (d *discarded) WriteHeader(status int)      { d.status = status }
