package db_test

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/frankandreas/family-hub/backend/internal/db"
	"github.com/frankandreas/family-hub/backend/internal/db/q"
)

// These tests write into alembic_version, the one table the package's own queries write.

func stored(t *testing.T, conn *sql.DB, version string) bool {
	t.Helper()
	var n int
	if err := conn.QueryRow("SELECT count(*) FROM alembic_version WHERE version_num = ?", version).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n > 0
}

func TestInTxCommitsOnSuccess(t *testing.T) {
	conn := migrated(t)
	err := db.InTx(t.Context(), conn, func(tx *q.Queries) error { return tx.RecordVersion(t.Context(), "x") })
	if err != nil || !stored(t, conn, "x") {
		t.Fatalf("InTx = %v, stored: %v; want nil, true", err, stored(t, conn, "x"))
	}
}

func TestInTxRollsBackOnAnError(t *testing.T) {
	conn := migrated(t)
	boom := errors.New("boom")
	err := db.InTx(t.Context(), conn, func(tx *q.Queries) error {
		if err := tx.RecordVersion(t.Context(), "x"); err != nil {
			t.Error(err)
		}
		return boom
	})
	if err != boom || stored(t, conn, "x") {
		t.Fatalf("InTx = %v, stored: %v; want boom, false", err, stored(t, conn, "x"))
	}
}

func TestInTxRollsBackOnAPanicAndLetsItGoOn(t *testing.T) {
	conn := migrated(t)
	func() {
		defer func() {
			if r := recover(); r != "oops" {
				t.Errorf("recovered %v; want the panic to go on", r)
			}
		}()
		_ = db.InTx(t.Context(), conn, func(tx *q.Queries) error {
			if err := tx.RecordVersion(t.Context(), "x"); err != nil {
				t.Error(err)
			}
			panic("oops")
		})
	}()
	// This also needs the one connection, which a transaction left open would hold
	if stored(t, conn, "x") {
		t.Error("what the panicking transaction wrote was stored")
	}
}

// A client may leave between the last query and the commit: that is its going away, not a fault of the database.
func TestInTxSaysTheContextEndedWhenItEndsAtTheCommit(t *testing.T) {
	conn := migrated(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	err := db.InTx(ctx, conn, func(tx *q.Queries) error {
		if err := tx.RecordVersion(t.Context(), "x"); err != nil {
			t.Error(err)
		}
		cancel()
		// database/sql rolls back in a goroutine of its own: the commit comes after it
		for {
			if _, err := tx.AlembicVersion(t.Context()); errors.Is(err, sql.ErrTxDone) {
				return nil
			}
			time.Sleep(time.Millisecond)
		}
	})
	if !errors.Is(err, context.Canceled) || stored(t, conn, "x") {
		t.Errorf("InTx = %v, stored: %v; want context canceled, false", err, stored(t, conn, "x"))
	}
}

// `hub reset-pin` writes beside the running server: a transaction that reads first and then writes waits its turn, too.
func TestInTxWaitsForAnotherProcess(t *testing.T) {
	url := "sqlite:///" + filepath.Join(t.TempDir(), "hub.db")
	var conns [2]*sql.DB
	for i := range conns {
		conn, err := db.Open(url)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { conn.Close() })
		conns[i] = conn
	}
	if err := db.Setup(conns[0]); err != nil {
		t.Fatal(err)
	}
	writing, done := make(chan struct{}), make(chan error, 1)
	go func() {
		done <- db.InTx(t.Context(), conns[0], func(tx *q.Queries) error {
			err := tx.RecordVersion(t.Context(), "x")
			close(writing)
			time.Sleep(200 * time.Millisecond)
			return err
		})
	}()
	<-writing
	err := db.InTx(t.Context(), conns[1], func(tx *q.Queries) error {
		if _, err := tx.AlembicVersion(t.Context()); err != nil {
			return err
		}
		return tx.RecordVersion(t.Context(), "y")
	})
	if other := <-done; err != nil || other != nil || !stored(t, conns[0], "x") || !stored(t, conns[0], "y") {
		t.Errorf("%v and %v, want both stored", err, other)
	}
}
