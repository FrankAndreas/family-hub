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
	"github.com/frankandreas/family-hub/backend/internal/config"
	"github.com/frankandreas/family-hub/backend/internal/db"
	"github.com/frankandreas/family-hub/backend/internal/keys"
	"github.com/frankandreas/family-hub/backend/internal/mailer"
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
		"MAIL_OUTBOX", "PLANNER_URL", "CHORES_URL", "MEALS_URL", "WALL_KEY", "PHOTO_DIR", "WALL_HOSTS", "ALLOWED_HOSTS", "COOKIE_DOMAIN", "INITIAL_ADMIN_PIN"} {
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

// started is `hub serve` as the environment says, once it answers at base. stop is the stop signal; ended is what serve
// returned.
func started(t *testing.T) (base string, client *http.Client, stop func(), ended <-chan error) {
	t.Helper()
	port := freePort(t)
	ctx, stop := context.WithCancel(context.Background())
	t.Cleanup(stop)
	done := make(chan error, 1)
	go func() { done <- serve(ctx, []string{"--port", port}) }()
	// Each request on a connection of its own: one opened ahead and never used would hold the stop for 5 seconds
	client = &http.Client{Transport: &http.Transport{DisableKeepAlives: true}}
	base = "http://127.0.0.1:" + port
	// The first parent's PIN is hashed at the real cost, which takes seconds under the race detector
	for deadline := time.Now().Add(30 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		answer, err := client.Get(base + "/health")
		if err == nil {
			answer.Body.Close()
			return base, client, stop, done
		}
		if time.Now().After(deadline) {
			t.Fatal(err)
		}
	}
}

func TestStartSetsUpAFreshDatabase(t *testing.T) {
	url := environment(t)
	t.Setenv("INITIAL_ADMIN_PIN", "4711")
	logged := captureLog(t)
	base, client, stop, ended := started(t)
	answer, err := client.Get(base + "/health")
	if err != nil {
		t.Fatal(err)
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
	answer, err = client.Get(base + "/api/keys")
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

// running is the app with this handler and its mails, serving on an address of its own. stop is the stop signal; ended
// is what serve returned.
func running(t *testing.T, conn *sql.DB, mails *mailer.Mailer, handler http.Handler, grace time.Duration) (addr string, stop func(), ended <-chan error) {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	done := make(chan error, 1)
	a := &app{conn: conn, mails: mails, handler: handler}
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
	addr, stop, ended := running(t, conn, mailer.New(config.Settings{}), http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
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
	addr, stop, ended := running(t, conn, mailer.New(config.Settings{}), http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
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

// post is a change as the hub's own pages send it; it returns the status and the body.
func post(client *http.Client, url, body string) (string, error) {
	r, err := http.NewRequest(http.MethodPost, url, strings.NewReader(body))
	if err != nil {
		return "", err
	}
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("X-Requested-With", "hub")
	answer, err := client.Do(r)
	if err != nil {
		return "", err
	}
	defer answer.Body.Close()
	content, err := io.ReadAll(answer.Body)
	return strconv.Itoa(answer.StatusCode) + " " + strings.TrimSpace(string(content)), err
}

// mailing is the app on a database with a parent who has an address, and mails that go to send.
func mailing(t *testing.T, send func(mailer.Mail) error, grace time.Duration) (conn *sql.DB, stop func(), ended <-chan error) {
	t.Helper()
	conn = opened(t, environment(t))
	if err := db.Setup(conn); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Exec(`INSERT INTO people (name, name_key, email, pin_hash, role, active, failed_logins, lockouts,
		token_version, created_at) VALUES ('Admin', 'admin', 'admin@example.org', '', 'PARENT', 1, 0, 0, 0, '2026-01-01 00:00:00')`,
	); err != nil {
		t.Fatal(err)
	}
	settings := config.Settings{ResendAPIKey: "test", MailFrom: "hub@example.org", HubPublicURL: "https://home.local.example.ch"}
	mails := mailer.New(settings)
	mails.Send = send
	addr, stop, ended := running(t, conn, mails, api.New(api.Deps{DB: conn, Settings: settings, Mailer: mails}), grace)
	client := &http.Client{Transport: &http.Transport{DisableKeepAlives: true}}
	if got, err := post(client, "http://"+addr+"/api/pin-reset", `{"name": "Admin"}`); err != nil || got != `200 {"ok":true}` {
		t.Fatalf("%s, %v", got, err)
	}
	return conn, stop, ended
}

func TestAStopWaitsForTheMail(t *testing.T) {
	sending, release := newBlocked(t)
	sent := make(chan mailer.Mail, 1)
	conn, stop, ended := mailing(t, func(mail mailer.Mail) error {
		sending.wait()
		sent <- mail
		return nil
	}, 5*time.Second)
	within(t, "the mail", sending.entered)
	stop()
	select {
	case err := <-ended:
		t.Fatalf("ended before the mail was sent: %v", err)
	case <-time.After(100 * time.Millisecond):
	}
	release()
	wantEnded(t, conn, ended)
	select {
	case mail := <-sent:
		if mail.To[0] != "admin@example.org" {
			t.Errorf("a mail to %q", mail.To)
		}
	default:
		t.Error("ended without the mail")
	}
}

func TestAMailThatNeverGoesDoesNotHoldTheStop(t *testing.T) {
	logged := captureLog(t)
	sending, _ := newBlocked(t)
	conn, stop, ended := mailing(t, func(mailer.Mail) error { sending.wait(); return nil }, 100*time.Millisecond)
	within(t, "the mail", sending.entered)
	stop()
	wantEnded(t, conn, ended)
	if text := logged.String(); !strings.Contains(text, "Mails were still waiting") || strings.Contains(text, "@") {
		t.Errorf("logged %q, want a line about the mails", text)
	}
}

// refusedAs checks that a command ended with these words and this exit code.
func refusedAs(t *testing.T, err error, code int, says string) {
	t.Helper()
	if want := (refusal{code, says}); err != want {
		t.Errorf("%v, want %v", err, want)
	}
}

// The last resorts on the NAS: `docker exec` starts them beside the running server.
func TestTheCommandsBesideARunningServer(t *testing.T) {
	url := environment(t)
	t.Setenv("INITIAL_ADMIN_PIN", "4711")
	t.Setenv("HUB_PUBLIC_URL", "https://home.local.example.ch")
	captureLog(t)
	base, client, stop, ended := started(t)
	tokenIn := func(text, title, page string) string {
		t.Helper()
		token, ok := strings.CutPrefix(text, title+"\nhttps://home.local.example.ch/"+page+"#token=")
		if !ok || strings.Count(token, "\n") != 1 {
			t.Fatalf("printed %q", text)
		}
		return strings.TrimSpace(token)
	}
	used := func(path, body string) {
		t.Helper()
		if got, err := post(client, base+path, body); err != nil || got != `200 {"ok":true}` {
			t.Errorf("%s: %s, %v", path, got, err)
		}
	}

	var out bytes.Buffer
	if err := resetPIN([]string{" admin"}, &out); err != nil {
		t.Fatal(err)
	}
	token := tokenIn(out.String(), "Reset link for Admin, valid for 30 minutes, at home only:", "reset-pin")
	used("/api/pin-reset/confirm", `{"token": "`+token+`", "pin": "2468"}`)
	if got, err := post(client, base+"/api/login", `{"name": "Admin", "pin": "2468"}`); err != nil || !strings.HasPrefix(got, "200") {
		t.Errorf("login: %s, %v", got, err)
	}

	noAddress := "No active person named 'Admin' with an address waiting for confirmation"
	refusedAs(t, confirmEmail([]string{"Admin"}, &out), 1, noAddress)
	conn := opened(t, url)
	if _, err := conn.Exec("UPDATE people SET email_pending = 'admin@example.org'"); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if err := confirmEmail([]string{"Admin"}, &out); err != nil {
		t.Fatal(err)
	}
	token = tokenIn(out.String(),
		"Confirmation link for Admin's new e-mail address, valid for 24 hours, at home only:", "confirm-email")
	used("/api/email-confirm", `{"token": "`+token+`"}`)
	var email string
	if err := conn.QueryRow("SELECT email FROM people").Scan(&email); err != nil || email != "admin@example.org" {
		t.Errorf("the address %q, %v", email, err)
	}

	// Without the hub's address
	t.Setenv("HUB_PUBLIC_URL", "")
	out.Reset()
	if err := resetPIN([]string{"Admin"}, &out); err != nil || !strings.Contains(out.String(), "\n/reset-pin#token=") ||
		!strings.HasSuffix(out.String(),
			"\n(HUB_PUBLIC_URL is not set: open this path on the hub's address, e.g. https://home.local.<domain>)\n") {
		t.Errorf("printed %q, %v", out.String(), err)
	}

	out.Reset()
	refusedAs(t, resetPIN([]string{"Nobody"}, &out), 1, "No active person named 'Nobody'")
	if _, err := conn.Exec("UPDATE people SET active = 0, email_pending = 'a@example.org'"); err != nil {
		t.Fatal(err)
	}
	refusedAs(t, resetPIN([]string{"Admin"}, &out), 1, "No active person named 'Admin'")
	refusedAs(t, confirmEmail([]string{"Admin"}, &out), 1, noAddress)
	for _, args := range [][]string{nil, {"a", "b"}} {
		refusedAs(t, resetPIN(args, &out), 2, "Usage: hub reset-pin <name>")
		refusedAs(t, confirmEmail(args, &out), 2, "Usage: hub confirm-email <name>")
	}
	if out.Len() != 0 {
		t.Errorf("printed %q", out.String())
	}
	stop()
	if err := within(t, "the end", ended); err != nil {
		t.Error(err)
	}
}

// Privacy review 2026-11-07: an address confirmation holds the address it went to, which mustn't stay when no new link
// is ever made.
func TestStartDropsExpiredLinks(t *testing.T) {
	url := environment(t)
	captureLog(t)
	conn := opened(t, url)
	if err := db.Setup(conn); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Exec(`INSERT INTO people (name, name_key, pin_hash, role, active, failed_logins, lockouts, token_version,
			created_at) VALUES ('Admin', 'admin', '', 'PARENT', 1, 0, 0, 0, '2026-01-01 00:00:00');
		INSERT INTO email_confirms (person_id, email, token_hash, created_at, expires_at) VALUES
			(1, 'old@example.org', 'a', '2020-01-01 00:00:00.000000', '2020-01-02 00:00:00.000000'),
			(1, 'new@example.org', 'b', '2020-01-01 00:00:00.000000', '2999-01-02 00:00:00.000000')`); err != nil {
		t.Fatal(err)
	}
	_, _, stop, ended := started(t)
	stop()
	if err := within(t, "the end", ended); err != nil {
		t.Error(err)
	}
	var kept string
	if err := conn.QueryRow("SELECT group_concat(email) FROM email_confirms").Scan(&kept); err != nil || kept != "new@example.org" {
		t.Errorf("kept %q, %v", kept, err)
	}
}

// libvips opens a file by what it holds, so the image must block the loaders that aren't for untrusted files
// (an SVG or a PDF named .jpg); the test pins the setting in the runtime stage.
func TestTheImageBlocksUntrustedLoaders(t *testing.T) {
	text, err := os.ReadFile("../../Dockerfile")
	if err != nil {
		t.Fatal(err)
	}
	runtime := string(text)[strings.LastIndex(string(text), "\nFROM "):]
	if !strings.Contains(runtime, "\nENV VIPS_BLOCK_UNTRUSTED=1\n") {
		t.Error("the runtime stage doesn't set VIPS_BLOCK_UNTRUSTED=1")
	}
}
