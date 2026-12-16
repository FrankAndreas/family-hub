package main

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/frankandreas/family-hub/backend/internal/api"
	"github.com/frankandreas/family-hub/backend/internal/db"
	"github.com/frankandreas/family-hub/backend/internal/keys"
)

func TestServeListensOn8000OrTheGivenPort(t *testing.T) {
	cases := []struct {
		args []string
		addr string
	}{
		{nil, ":8000"},
		{[]string{"--port", "8101"}, ":8101"},
		{[]string{"--port=8101"}, ":8101"},
	}
	for _, c := range cases {
		addr, err := serveAddr(c.args)
		if err != nil || addr != c.addr {
			t.Errorf("%v: %q %v, want %q", c.args, addr, err, c.addr)
		}
	}
	for _, bad := range [][]string{{"--port"}, {"--port", "x"}, {"--port", "0"}, {"--port", "70000"}, {"other"}} {
		if addr, err := serveAddr(bad); err == nil {
			t.Errorf("%v: %q, want an error", bad, addr)
		}
	}
}

// environment points the commands at a database and data folder of this test's own; every other setting is unset.
func environment(t *testing.T) (url string) {
	t.Helper()
	for _, name := range []string{"HUB_PUBLIC_URL", "CF_TEAM_DOMAIN", "CF_AUDIENCE", "RESEND_API_KEY", "MAIL_FROM",
		"PLANNER_URL", "PHOTO_DIR", "WALL_HOSTS", "COOKIE_DOMAIN", "INITIAL_ADMIN_PIN"} {
		t.Setenv(name, "")
	}
	dir := t.TempDir()
	url = "sqlite:///" + filepath.Join(dir, "hub.db")
	t.Setenv("DATABASE_URL", url)
	t.Setenv("DATA_DIR", dir)
	return url
}

func opened(t *testing.T, url string) *sql.DB {
	t.Helper()
	conn, err := db.Open(url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	return conn
}

func TestBackupAndRestoreUseTheDatabaseOfDatabaseURL(t *testing.T) {
	url := environment(t)
	// Neither depends on the other settings: the update script must get its backup whatever is wrong with them
	t.Setenv("HUB_PUBLIC_URL", "http://wrong.example.ch")
	conn := opened(t, url)
	if err := db.Setup(conn); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := backup([]string{"-"}, &out); err != nil {
		t.Fatal(err)
	}
	if !bytes.HasPrefix(out.Bytes(), []byte("SQLite format 3\x00")) {
		t.Error("not an SQLite file")
	}
	if _, err := conn.Exec("DROP TABLE wall_settings"); err != nil {
		t.Fatal(err)
	}
	if err := restore([]string{"-"}, &out); err != nil {
		t.Fatal(err)
	}
	var rows int
	if err := conn.QueryRow("SELECT count(*) FROM wall_settings").Scan(&rows); err != nil {
		t.Errorf("after the restore: %v", err)
	}
	for _, bad := range [][]string{nil, {"a", "b"}} {
		if err := backup(bad, &out); err == nil {
			t.Errorf("backup %v: no error", bad)
		}
		if err := restore(bad, &out); err == nil {
			t.Errorf("restore %v: no error", bad)
		}
	}
}

// The container has no tzdata of its own to rely on: time/tzdata is linked in (main.go), so the family's zone loads
// even where ZONEINFO points nowhere.
func TestTimeZoneIsBuiltIn(t *testing.T) {
	t.Setenv("ZONEINFO", t.TempDir())
	if _, err := time.LoadLocation("Europe/Zurich"); err != nil {
		t.Fatal(err)
	}
}

// wantUntouched: the start never reached the database.
func wantUntouched(t *testing.T, url string) {
	t.Helper()
	var tables int
	if err := opened(t, url).QueryRow("SELECT count(*) FROM sqlite_master").Scan(&tables); err != nil {
		t.Fatal(err)
	}
	if tables != 0 {
		t.Errorf("the start ran: %d tables and indexes", tables)
	}
}

func TestATakenPortEndsServeBeforeTheStart(t *testing.T) {
	url := environment(t)
	captureLog(t)
	taken, err := net.Listen("tcp", ":0")
	if err != nil {
		t.Fatal(err)
	}
	defer taken.Close()
	ended := make(chan error, 1)
	go func() {
		ended <- serve(t.Context(), []string{"--port", strconv.Itoa(taken.Addr().(*net.TCPAddr).Port)})
	}()
	if err := within(t, "serve", ended); !errors.Is(err, syscall.EADDRINUSE) {
		t.Errorf("serve: %v, want the port in use", err)
	}
	wantUntouched(t, url)
}

func TestAWrongSettingEndsServeBeforeTheStart(t *testing.T) {
	url := environment(t)
	t.Setenv("HUB_PUBLIC_URL", "http://home.local.example.ch")
	ended := make(chan error, 1)
	go func() { ended <- serve(t.Context(), nil) }()
	if err := within(t, "serve", ended); err == nil || !strings.Contains(err.Error(), "HUB_PUBLIC_URL") {
		t.Errorf("serve: %v, want an error naming HUB_PUBLIC_URL", err)
	}
	wantUntouched(t, url)
}

func TestABrokenKeyEndsServeBeforeTheStart(t *testing.T) {
	url := environment(t)
	captureLog(t)
	if err := os.WriteFile(filepath.Join(os.Getenv("DATA_DIR"), keys.File), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	ctx, stop := context.WithCancel(t.Context())
	ended := make(chan error, 1)
	go func() { ended <- serve(ctx, []string{"--port", freePort(t)}) }()
	// A start that wrongly succeeds ends as well
	time.AfterFunc(time.Second, stop)
	if err := within(t, "serve", ended); err == nil || !strings.Contains(err.Error(), keys.File) {
		t.Errorf("serve: %v, want an error naming %s", err, keys.File)
	}
	wantUntouched(t, url)
}

// freePort is a port that was free a moment ago.
func freePort(t *testing.T) string {
	t.Helper()
	free, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer free.Close()
	return strconv.Itoa(free.Addr().(*net.TCPAddr).Port)
}

func TestStartSetsUpAFreshDatabase(t *testing.T) {
	url := environment(t)
	t.Setenv("INITIAL_ADMIN_PIN", "4711")
	logged := captureLog(t)
	port := freePort(t)
	ctx, stop := context.WithCancel(t.Context())
	defer stop()
	ended := make(chan error, 1)
	go func() { ended <- serve(ctx, []string{"--port", port}) }()
	// Each request on a connection of its own: one opened ahead and never used would hold the stop for 5 seconds
	client := &http.Client{Transport: &http.Transport{DisableKeepAlives: true}}
	var answer *http.Response
	var err error
	// The first parent's PIN is hashed at the real cost, which takes seconds under the race detector
	for deadline := time.Now().Add(30 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		if answer, err = client.Get("http://127.0.0.1:" + port + "/health"); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal(err)
		}
	}
	answer.Body.Close()
	// Security review 2026-10-29: the signing key is made before the first request (no race between two of them)
	if _, err := os.Stat(filepath.Join(os.Getenv("DATA_DIR"), keys.File)); err != nil {
		t.Errorf("the signing key: %v", err)
	}
	if answer.StatusCode != http.StatusOK {
		t.Errorf("health: %s", answer.Status)
	}
	// The logins are checked with that key
	answer, err = client.Get("http://127.0.0.1:" + port + "/api/keys")
	if err != nil {
		t.Fatal(err)
	}
	defer answer.Body.Close()
	published, err := io.ReadAll(answer.Body)
	if err != nil {
		t.Fatal(err)
	}
	if key, err := keys.Load(os.Getenv("DATA_DIR")); err != nil || !strings.Contains(string(published), key.ID) {
		t.Errorf("%v; published %s", err, published)
	}
	stop()
	if err := within(t, "the end", ended); err != nil {
		t.Error(err)
	}
	var version string
	if err := opened(t, url).QueryRow("SELECT version_num FROM alembic_version").Scan(&version); err != nil || version != db.Head {
		t.Errorf("version %q, %v; want %s", version, err, db.Head)
	}
	var name, role string
	if err := opened(t, url).QueryRow("SELECT name, role FROM people").Scan(&name, &role); err != nil || name != "Admin" || role != "PARENT" {
		t.Errorf("the first parent: %q, %q, %v", name, role, err)
	}
	// How the PIN is found after the installation (README_DOCKER.md)
	if !strings.Contains(logged.String(), "Created parent 'Admin' with INITIAL PIN 4711.") {
		t.Errorf("logged %q, want the first parent's PIN", logged)
	}
	if !strings.Contains(logged.String(), "Login from outside: off. Mails: off.") {
		t.Errorf("logged %q, want the summary of the settings", logged)
	}
}

// captureLog collects what is logged through the default logger until the test ends.
func captureLog(t *testing.T) *bytes.Buffer {
	t.Helper()
	var out bytes.Buffer
	before := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&out, nil)))
	t.Cleanup(func() { slog.SetDefault(before) })
	return &out
}

// within is what comes through the channel; the test ends when nothing does.
func within[T any](t *testing.T, what string, c <-chan T) T {
	t.Helper()
	select {
	case v := <-c:
		return v
	case <-time.After(5 * time.Second):
		t.Fatalf("%s: nothing after 5 seconds", what)
		panic("unreachable")
	}
}

// blocked is a step that tells when it is reached and then waits to be released, at the latest when the test ends.
type blocked struct{ entered, release chan struct{} }

func newBlocked(t *testing.T) (b blocked, release func()) {
	b = blocked{make(chan struct{}), make(chan struct{})}
	release = sync.OnceFunc(func() { close(b.release) })
	t.Cleanup(release)
	return b, release
}

func (b blocked) wait() {
	close(b.entered)
	<-b.release
}

// running is the app on a fresh database, serving on an address of its own. stop is the stop signal; ended is what serve
// returned.
func running(t *testing.T, conn *sql.DB, handler http.Handler, grace time.Duration) (addr string, stop func(), ended <-chan error) {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	done := make(chan error, 1)
	a := &app{conn: conn, handler: handler}
	go func() { done <- a.serve(ctx, listener, grace) }()
	return listener.Addr().String(), cancel, done
}

// wantStopping: the app takes no more connections, but hasn't ended, and its database is still open.
func wantStopping(t *testing.T, conn *sql.DB, addr string, ended <-chan error) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(time.Millisecond) {
		conn, err := net.Dial("tcp", addr)
		if err != nil {
			break
		}
		conn.Close()
		if time.Now().After(deadline) {
			t.Fatal("still takes connections")
		}
	}
	select {
	case err := <-ended:
		t.Fatalf("ended before its work did: %v", err)
	case <-time.After(50 * time.Millisecond):
	}
	if err := conn.Ping(); err != nil {
		t.Errorf("the database: %v", err)
	}
}

func wantEnded(t *testing.T, conn *sql.DB, ended <-chan error) {
	t.Helper()
	if err := within(t, "the end", ended); err != nil {
		t.Error(err)
	}
	if conn.Ping() == nil {
		t.Error("the database is still open")
	}
}

func TestARunningRequestGetsItsAnswerWhenTheAppStops(t *testing.T) {
	conn := opened(t, environment(t))
	if err := db.Setup(conn); err != nil {
		t.Fatal(err)
	}
	hub := api.New(api.Deps{DB: conn})
	request, release := newBlocked(t)
	addr, stop, ended := running(t, conn, http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		request.wait()
		hub.ServeHTTP(rw, r)
	}), 5*time.Second)
	req, err := http.NewRequest(http.MethodGet, "http://"+addr+"/health", nil)
	if err != nil {
		t.Fatal(err)
	}
	answer := make(chan string, 1)
	go func() {
		r, err := http.DefaultClient.Do(req)
		if err != nil {
			answer <- err.Error()
			return
		}
		defer r.Body.Close()
		body, err := io.ReadAll(r.Body)
		if err != nil {
			answer <- err.Error()
			return
		}
		answer <- r.Status + " " + string(body)
	}()
	within(t, "the request", request.entered)
	stop()
	wantStopping(t, conn, addr, ended)
	release()
	if got := within(t, "the answer", answer); !strings.HasPrefix(got, "200 OK") || !strings.Contains(got, `"ok"`) {
		t.Errorf("answered %s", got)
	}
	wantEnded(t, conn, ended)
}

func TestWhatNeverEndsDoesNotHoldTheStop(t *testing.T) {
	conn := opened(t, environment(t))
	logged := captureLog(t)
	entered, cutOff := make(chan struct{}), make(chan struct{})
	addr, stop, ended := running(t, conn, http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		close(entered)
		<-r.Context().Done()
		close(cutOff)
	}), 100*time.Millisecond)
	go func() {
		if r, err := http.Get("http://" + addr); err == nil {
			r.Body.Close()
		}
	}()
	within(t, "the request", entered)
	stop()
	wantEnded(t, conn, ended)
	within(t, "the request's end", cutOff)
	if !strings.Contains(logged.String(), "Requests") {
		t.Errorf("logged %q, want a line about the requests", logged)
	}
}
