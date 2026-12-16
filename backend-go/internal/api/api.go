// Package api builds the HTTP handler: the hub's routes, served with Huma on net/http.
package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humago"

	"github.com/frankandreas/family-hub/backend/internal/apierr"
	"github.com/frankandreas/family-hub/backend/internal/config"
)

// Deps is what the handlers need. Its fields come with the parts that use them.
type Deps struct {
	DB       *sql.DB
	Settings config.Settings
	// Now is the clock of the hub's rules (nil: the real one); tests fix it.
	Now func() time.Time
}

type server struct {
	Deps
	api huma.API
}

// New returns the API handler.
func New(deps Deps) http.Handler {
	if deps.Now == nil {
		deps.Now = time.Now
	}
	mux := http.NewServeMux()
	s := &server{Deps: deps, api: humago.New(mux, newConfig())}
	s.registerHealth()
	return unrouted(mux)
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
	huma.Register(s.api, huma.Operation{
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
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(own.status)
		_ = json.NewEncoder(w).Encode(apierr.New(own.status, http.StatusText(own.status), nil))
	})
}

// discarded is an answer nobody gets: only its status and headers are kept.
type discarded struct {
	header http.Header
	status int
}

func (d *discarded) Header() http.Header         { return d.header }
func (d *discarded) Write(b []byte) (int, error) { return len(b), nil }
func (d *discarded) WriteHeader(status int)      { d.status = status }
