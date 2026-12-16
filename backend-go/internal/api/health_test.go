package api_test

import (
	"database/sql"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/frankandreas/family-hub/backend/internal/api"
	"github.com/frankandreas/family-hub/backend/internal/db"
)

func newAPI(t *testing.T) (http.Handler, *sql.DB) {
	t.Helper()
	conn, err := db.Open("sqlite:///" + filepath.Join(t.TempDir(), "hub.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	if err := db.Setup(conn); err != nil {
		t.Fatal(err)
	}
	return api.New(api.Deps{DB: conn}), conn
}

func want(t *testing.T, h http.Handler, method, path string, status int, body string) http.Header {
	t.Helper()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(method, path, nil))
	if got := strings.TrimSpace(rec.Body.String()); rec.Code != status || got != body {
		t.Errorf("%s %s: %d %s, want %d %s", method, path, rec.Code, got, status, body)
	}
	if got := rec.Header().Get("Content-Type"); got != "application/json" {
		t.Errorf("%s %s: Content-Type %q", method, path, got)
	}
	return rec.Header()
}

func TestHealth(t *testing.T) {
	h, _ := newAPI(t)
	want(t, h, "GET", "/health", 200, `{"status":"ok"}`)
}

// "ok" only when the backend can read its database
func TestHealthFailsWithoutAReadableDatabase(t *testing.T) {
	h, conn := newAPI(t)
	if _, err := conn.Exec("DROP TABLE people"); err != nil {
		t.Fatal(err)
	}
	want(t, h, "GET", "/health", 503, `{"status":"database unreadable"}`)
}

func TestUnknownPathsAndMethods(t *testing.T) {
	h, _ := newAPI(t)
	// Also paths the mux would redirect to a cleaner one
	for _, path := range []string{"/nope", "//nope", "/a/../nope", "//health", "/./health", "/a/../health"} {
		header := want(t, h, "GET", path, 404, `{"detail":"Not Found"}`)
		if got := header.Get("Location"); got != "" {
			t.Errorf("GET %s: Location %q", path, got)
		}
	}
	for _, method := range []string{"PUT", "HEAD"} {
		header := want(t, h, method, "/health", 405, `{"detail":"Method Not Allowed"}`)
		if got := header.Get("Allow"); got != "GET" {
			t.Errorf("%s /health: Allow %q, want GET", method, got)
		}
	}
	// The API's document isn't published
	for _, path := range []string{"/openapi.json", "/openapi.yaml", "/docs", "/schemas/x"} {
		want(t, h, "GET", path, 404, `{"detail":"Not Found"}`)
	}
}
