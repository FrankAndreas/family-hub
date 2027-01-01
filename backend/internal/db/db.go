// Package db opens the SQLite database and brings it to the schema of version 0010, the last migration (Alembic) of
// the Python backend this one replaced. The Go backend does not migrate: an empty database gets the schema, a
// database at 0010 is used as it is, anything else is refused. Both get the tables added since (added.sql).
package db

import (
	"context"
	"database/sql"
	_ "embed"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	_ "github.com/mattn/go-sqlite3"

	"github.com/frankandreas/family-hub/backend/internal/db/q"
)

// Head is the schema version this backend works on (in the table alembic_version, named by the tool that began it).
const Head = "0010"

// create_0010.sql holds the statements Alembic ran, so a new database has the same schema as an older one.
//
//go:embed create_0010.sql
var createSchema string

// added.sql makes the tables this backend has added since, where they are missing.
//
//go:embed added.sql
var addedSchema string

// Open opens the database of a URL (sqlite:///relative.db, sqlite:////absolute.db), creating its
// folder. Every connection enforces foreign keys; there is exactly one connection, which serialises all access
// (SQLite allows one writer anyway, and the default rollback journal blocks readers during a write: one handle
// avoids "database is locked" without retries). No WAL. A transaction takes the write lock at its start, waiting for
// another process (a command beside the server): taking it only after a read would fail at once.
func Open(url string) (*sql.DB, error) {
	const prefix = "sqlite:///"
	path, ok := strings.CutPrefix(url, prefix)
	if !ok || path == "" {
		return nil, fmt.Errorf("db: %w", errNotSQLite(url))
	}
	dsn := "file::memory:"
	if path != ":memory:" {
		// A path with "?" or "#" is not supported (the driver would read it as DSN options)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return nil, fmt.Errorf("db: %w", err)
		}
		dsn = "file:" + path
	}
	conn, err := sql.Open("sqlite3", dsn+"?_foreign_keys=on&_busy_timeout=5000&_txlock=immediate")
	if err != nil {
		return nil, fmt.Errorf("db: %w", err)
	}
	conn.SetMaxOpenConns(1)
	if err := conn.Ping(); err != nil {
		conn.Close()
		return nil, fmt.Errorf("db: %w", err)
	}
	return conn, nil
}

var schemeOf = regexp.MustCompile(`^([a-z][a-z0-9+.-]*)://`)

// errNotSQLite says what is wrong with DATABASE_URL, with no more of it than its scheme: a URL of another kind of
// database may have a password.
func errNotSQLite(url string) error {
	if strings.HasPrefix(url, "sqlite://") {
		return errors.New("DATABASE_URL names no file after sqlite:///; it must be like sqlite:////data/hub.db")
	}
	if scheme := schemeOf.FindStringSubmatch(url); scheme != nil {
		return fmt.Errorf("DATABASE_URL must be the sqlite:/// URL of a file, not this %s:// one", scheme[1])
	}
	return errors.New("DATABASE_URL must be the sqlite:/// URL of a file")
}

// Setup creates the schema in an empty database (and records version 0010), accepts a database at 0010 and refuses
// everything else with an error naming what it found.
func Setup(conn *sql.DB) error {
	var versioned, tables int
	if err := conn.QueryRow(`SELECT
			coalesce(sum(name = 'alembic_version'), 0), count(*)
		FROM sqlite_master WHERE type = 'table' AND name NOT LIKE 'sqlite\_%' ESCAPE '\'`).Scan(&versioned, &tables); err != nil {
		return fmt.Errorf("db: %w", err)
	}
	switch {
	case tables == 0:
		return create(conn)
	case versioned == 0:
		return errors.New("db: the database has tables but no alembic_version: not a hub database")
	}
	versions, err := q.New(conn).AlembicVersion(context.Background())
	if err != nil {
		return fmt.Errorf("db: %w", err)
	}
	if len(versions) != 1 || versions[0] != Head {
		return fmt.Errorf("db: the database is at version %q, this backend needs %s", strings.Join(versions, ","), Head)
	}
	if _, err := conn.Exec(addedSchema); err != nil {
		return fmt.Errorf("db: adding the new tables: %w", err)
	}
	return nil
}

func create(conn *sql.DB) error {
	tx, err := conn.Begin()
	if err != nil {
		return fmt.Errorf("db: %w", err)
	}
	defer tx.Rollback()
	if _, err := tx.Exec(createSchema); err != nil {
		return fmt.Errorf("db: creating the schema: %w", err)
	}
	if _, err := tx.Exec(addedSchema); err != nil {
		return fmt.Errorf("db: adding the new tables: %w", err)
	}
	if err := q.New(tx).RecordVersion(context.Background(), Head); err != nil {
		return fmt.Errorf("db: %w", err)
	}
	return tx.Commit()
}

// InTx runs fn in a transaction: committed when fn returns nil, rolled back when it returns an error or panics (the
// panic goes on). There is one database connection: inside fn use the tx, never the *sql.DB, which would wait for
// the connection the transaction holds. When ctx ends before the commit, the error is ctx's.
func InTx(ctx context.Context, conn *sql.DB, fn func(tx *q.Queries) error) error {
	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	done := false
	defer func() {
		if !done {
			_ = tx.Rollback()
		}
	}()
	if err := fn(q.New(tx)); err != nil {
		return err
	}
	done = true
	err = tx.Commit()
	if errors.Is(err, sql.ErrTxDone) && ctx.Err() != nil {
		// database/sql has rolled back already because ctx ended, and says only that the transaction is over
		return ctx.Err()
	}
	return err
}
