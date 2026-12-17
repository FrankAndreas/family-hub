// Command hub is the family hub's backend: serve (default; --port for another port than 8000), healthcheck,
// backup <path|-> and restore <path|-> (a consistent copy of the database and back, for the update script), reset-pin <name>
// and confirm-email <name> (the last resorts when no mail arrives).
package main

import (
	"context"
	"database/sql"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"
	_ "time/tzdata" // the family's time zone, also where the system has none

	"github.com/frankandreas/family-hub/backend/internal/api"
	"github.com/frankandreas/family-hub/backend/internal/config"
	"github.com/frankandreas/family-hub/backend/internal/db"
	"github.com/frankandreas/family-hub/backend/internal/db/q"
	"github.com/frankandreas/family-hub/backend/internal/family"
	"github.com/frankandreas/family-hub/backend/internal/keys"
	"github.com/frankandreas/family-hub/backend/internal/links"
	"github.com/frankandreas/family-hub/backend/internal/mailer"
	"github.com/frankandreas/family-hub/backend/internal/pins"
	"github.com/frankandreas/family-hub/go/pictures"
)

func main() {
	cmd, args := "serve", []string{}
	if len(os.Args) > 1 {
		cmd, args = os.Args[1], os.Args[2:]
	}
	var err error
	switch cmd {
	case "serve":
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		err = serve(ctx, args)
	case "healthcheck":
		err = healthcheck()
	case "backup":
		err = backup(args, os.Stdout)
	case "restore":
		err = restore(args, os.Stdin)
	case "reset-pin":
		err = resetPIN(args, os.Stdout)
	case "confirm-email":
		err = confirmEmail(args, os.Stdout)
	default:
		err = fmt.Errorf("unknown command %q (serve, healthcheck, backup, restore, reset-pin, confirm-email)", cmd)
	}
	var refused refusal
	if errors.As(err, &refused) {
		fmt.Fprintln(os.Stderr, refused.says)
		os.Exit(refused.code)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "hub:", err)
		os.Exit(1)
	}
}

// serve runs the hub until ctx ends (the stop signal).
func serve(ctx context.Context, args []string) error {
	addr, err := serveAddr(args)
	if err != nil {
		return err
	}
	settings, err := config.FromEnv(os.Getenv)
	if err != nil {
		return err
	}
	settings.LogSummary()
	// libvips, for the wall's photos: one thread and no cache of its own, as the NAS has little memory
	if err := pictures.Start(); err != nil {
		return err
	}
	conn, err := db.Open(settings.DatabaseURL)
	if err != nil {
		return err
	}
	defer conn.Close() // for a start that fails; app.serve closes it itself
	// Before the database is set up: a start that can't serve leaves it alone
	listener, err := net.Listen("tcp", addr)
	if err != nil {
		return err
	}
	defer listener.Close() // for a start that fails, as above
	// The signing key, made now if new (not by two first requests at once)
	key, err := keys.Load(settings.DataDir)
	if err != nil {
		return err
	}
	if err := db.Setup(conn); err != nil {
		return err
	}
	pin, created, err := family.SeedAdmin(ctx, conn, settings.InitialAdminPIN, pins.Cost)
	if err != nil {
		return err
	}
	if created {
		// The only PIN that is ever logged: README_DOCKER.md says to look for INITIAL PIN
		slog.Warn(fmt.Sprintf(
			"Created parent 'Admin' with INITIAL PIN %s. Log in and change it in the settings.", pin))
	}
	// Links that expired while no new one was made (privacy review 2026-11-07)
	if err := db.InTx(ctx, conn, func(tx *q.Queries) error {
		return links.New(conn, settings.HubPublicURL, time.Now).DropExpired(ctx, tx)
	}); err != nil {
		return err
	}
	mails := mailer.New(settings)
	a := &app{conn: conn, mails: mails, handler: api.New(api.Deps{DB: conn, Settings: settings, Key: key, Mailer: mails})}
	return a.serve(ctx, listener, stopWithin)
}

// stopWithin is how long stopping may take in all: Docker kills the app 10 seconds after the stop signal.
const stopWithin = 8 * time.Second

// app is the running hub: the handler, and the database and the mails it uses.
type app struct {
	conn    *sql.DB
	mails   *mailer.Mailer
	handler http.Handler
}

// serve answers the listener's requests until ctx ends. Then it takes no more, lets those running and the mails they
// handed over finish within grace, and closes the database last.
func (a *app) serve(ctx context.Context, listener net.Listener, grace time.Duration) error {
	srv := &http.Server{Handler: a.handler, ReadHeaderTimeout: 10 * time.Second}
	served := make(chan error, 1)
	go func() { served <- srv.Serve(listener) }()
	var failed error
	select {
	case failed = <-served:
	case <-ctx.Done():
	}
	stopping, cancel := context.WithTimeout(context.Background(), grace)
	defer cancel()
	if err := srv.Shutdown(stopping); err != nil {
		slog.Warn("Requests were still running at the stop and are cut off", "error", err)
		srv.Close()
		// Requests that outlast the grace (a queued PIN check, say) may still reach the database after the close below
		// and log "sql: database is closed"; the process exits anyway and SQLite's journal covers what they left.
	}
	if !a.mails.Wait(stopping) {
		slog.Warn("Mails were still waiting at the stop and are lost")
	}
	return errors.Join(failed, a.conn.Close())
}

// backup writes a consistent copy of the database to the path given, or to out for "-" (the update script's backup).
func backup(args []string, out io.Writer) error {
	if len(args) != 1 {
		return errors.New("usage: hub backup <path|->")
	}
	return db.Backup(config.DatabaseURL(os.Getenv), args[0], out)
}

// restore puts a backup back, from the path given or from in for "-"; the server must be stopped.
func restore(args []string, in io.Reader) error {
	if len(args) != 1 {
		return errors.New("usage: hub restore <path|->")
	}
	return db.Restore(config.DatabaseURL(os.Getenv), args[0], in)
}

// refusal is the end of a command that can't do what it was asked: what it says, as it is, and the exit code.
type refusal struct {
	code int
	says string
}

func (r refusal) Error() string { return r.says }

// resetPIN is the last resort for a forgotten PIN, on the NAS: it prints a reset link (30 minutes, once), also without
// the mail settings and for people without an e-mail address.
func resetPIN(args []string, out io.Writer) error {
	if len(args) != 1 {
		return refusal{2, "Usage: hub reset-pin <name>"}
	}
	people, end, err := peopleOfDatabase()
	if err != nil {
		return err
	}
	defer end()
	person, link, ok, err := people.ResetLink(context.Background(), args[0])
	if err != nil {
		return err
	}
	if !ok {
		return refusal{1, fmt.Sprintf("No active person named '%s'", args[0])}
	}
	return printLink(out, fmt.Sprintf("Reset link for %s, valid for 30 minutes, at home only:", person.Name), link)
}

// confirmEmail is the last resort to confirm a person's new e-mail address, on the NAS: it prints the confirmation link
// (24 hours, once), also without the mail settings.
func confirmEmail(args []string, out io.Writer) error {
	if len(args) != 1 {
		return refusal{2, "Usage: hub confirm-email <name>"}
	}
	people, end, err := peopleOfDatabase()
	if err != nil {
		return err
	}
	defer end()
	person, link, ok, err := people.ConfirmLink(context.Background(), args[0])
	if err != nil {
		return err
	}
	if !ok {
		return refusal{1, fmt.Sprintf("No active person named '%s' with an address waiting for confirmation", args[0])}
	}
	return printLink(out,
		fmt.Sprintf("Confirmation link for %s's new e-mail address, valid for 24 hours, at home only:", person.Name), link)
}

// peopleOfDatabase are the people of the database the settings name, beside a running server; end closes it.
func peopleOfDatabase() (people *family.People, end func(), err error) {
	settings, err := config.FromEnv(os.Getenv)
	if err != nil {
		return nil, nil, err
	}
	conn, err := db.Open(settings.DatabaseURL)
	if err != nil {
		return nil, nil, err
	}
	pin := pins.New(conn, time.Now, pins.Cost)
	return family.New(conn, settings, pin, mailer.New(settings), time.Now), func() { conn.Close() }, nil
}

func printLink(out io.Writer, title, link string) error {
	text := title + "\n" + link + "\n"
	if strings.HasPrefix(link, "/") {
		text += "(HUB_PUBLIC_URL is not set: open this path on the hub's address, e.g. https://home.local.<domain>)\n"
	}
	_, err := io.WriteString(out, text)
	return err
}

// serveAddr reads serve's options: the port, 8000 unless --port says otherwise (the browser tests run it on another).
func serveAddr(args []string) (string, error) {
	flags := flag.NewFlagSet("serve", flag.ContinueOnError)
	port := flags.Int("port", 8000, "the port to listen on")
	if err := flags.Parse(args); err != nil {
		return "", err
	}
	if flags.NArg() > 0 {
		return "", fmt.Errorf("serve takes no arguments, only --port")
	}
	if *port < 1 || *port > 65535 {
		return "", fmt.Errorf("--port %d is no port", *port)
	}
	return fmt.Sprintf(":%d", *port), nil
}

// healthcheck exits 0 when the running server answers /health (for the compose healthcheck).
func healthcheck() error {
	client := &http.Client{Timeout: 5 * time.Second}
	resp, err := client.Get("http://localhost:8000/health")
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("health answered %s", resp.Status)
	}
	return nil
}
