// Command hub is the family hub's backend: serve (default; --port for another port than 8000), healthcheck,
// backup <path|-> and restore <path|-> (a consistent copy of the database and back, for the update script).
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
	"syscall"
	"time"
	_ "time/tzdata" // the family's time zone, also where the system has none

	"github.com/frankandreas/family-hub/backend/internal/api"
	"github.com/frankandreas/family-hub/backend/internal/config"
	"github.com/frankandreas/family-hub/backend/internal/db"
	"github.com/frankandreas/family-hub/backend/internal/family"
	"github.com/frankandreas/family-hub/backend/internal/keys"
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
	default:
		err = fmt.Errorf("unknown command %q (serve, healthcheck, backup, restore)", cmd)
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
	pin, created, err := family.SeedAdmin(ctx, conn, settings.InitialAdminPIN, pinCost)
	if err != nil {
		return err
	}
	if created {
		// The only PIN that is ever logged: README_DOCKER.md says to look for INITIAL PIN
		slog.Warn(fmt.Sprintf(
			"Created parent 'Admin' with INITIAL PIN %s. Log in and change it in the settings.", pin))
	}
	a := &app{conn: conn, handler: api.New(api.Deps{DB: conn, Settings: settings, Key: key})}
	return a.serve(ctx, listener, stopWithin)
}

// pinCost is bcrypt's cost for the PINs, as in the Python backend.
const pinCost = 12

// stopWithin is how long stopping may take in all: Docker kills the app 10 seconds after the stop signal.
const stopWithin = 8 * time.Second

// app is the running hub: the handler and the database it uses.
type app struct {
	conn    *sql.DB
	handler http.Handler
}

// serve answers the listener's requests until ctx ends. Then it takes no more, lets those running finish
// within grace, and closes the database last.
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
