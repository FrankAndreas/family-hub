package db_test

import (
	"bytes"
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/frankandreas/family-hub/backend/internal/db"
)

// backedUp is a database with Lena, her backup, and then her name changed to Mia.
func backedUp(t *testing.T) (u string, backup []byte) {
	t.Helper()
	u = withData(t)
	var buf bytes.Buffer
	if err := db.Backup(u, "-", &buf); err != nil {
		t.Fatal(err)
	}
	conn, err := db.Open(u)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	exec(t, conn, "UPDATE people SET name = 'Mia'")
	return u, buf.Bytes()
}

func wantName(t *testing.T, u, want string) {
	t.Helper()
	conn, err := sql.Open("sqlite3", "file:"+pathOf(u)+"?mode=ro")
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	var name string
	if err := conn.QueryRow("SELECT name FROM people").Scan(&name); err != nil || name != want {
		t.Errorf("the person is %q, %v; want %s", name, err, want)
	}
}

func pathOf(u string) string { return strings.TrimPrefix(u, "sqlite:///") }

func inode(t *testing.T, path string) uint64 {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	return info.Sys().(*syscall.Stat_t).Ino
}

func TestRestorePutsABackupBack(t *testing.T) {
	u, backup := backedUp(t)
	before := inode(t, pathOf(u))
	if err := db.Restore(u, "-", bytes.NewReader(backup)); err != nil {
		t.Fatal(err)
	}
	wantName(t, u, "Lena")
	// The same file, so it keeps its owner and mode
	if after := inode(t, pathOf(u)); after != before {
		t.Errorf("inode %d, was %d", after, before)
	}
}

func TestRestoreFromAFileLeavesTheFileAlone(t *testing.T) {
	u, backup := backedUp(t)
	src := filepath.Join(t.TempDir(), "backup.db")
	if err := os.WriteFile(src, backup, 0o400); err != nil {
		t.Fatal(err)
	}
	if err := db.Restore(u, src, nil); err != nil {
		t.Fatal(err)
	}
	wantName(t, u, "Lena")
	if after, err := os.ReadFile(src); err != nil || !bytes.Equal(after, backup) {
		t.Errorf("the backup changed: %v", err)
	}
	if err := db.Restore(u, src+".none", nil); err == nil {
		t.Error("a missing backup was restored")
	}
}

func TestRestoreRefusesWhatIsNoDatabase(t *testing.T) {
	u, backup := backedUp(t)
	before, err := os.ReadFile(pathOf(u))
	if err != nil {
		t.Fatal(err)
	}
	// An SQLite file of something else
	other := filepath.Join(t.TempDir(), "other.db")
	conn, err := db.Open("sqlite:///" + other)
	if err != nil {
		t.Fatal(err)
	}
	exec(t, conn, "CREATE TABLE people (id INTEGER)")
	conn.Close()
	foreign, err := os.ReadFile(other)
	if err != nil {
		t.Fatal(err)
	}
	for name, content := range map[string][]byte{
		"nothing":            nil,
		"half a backup":      backup[:len(backup)/2],
		"its first page":     backup[:4096],
		"a backup's header":  backup[:100],
		"a text":             []byte("no database"),
		"another database":   foreign,
		"a still zipped one": append([]byte{0x1f, 0x8b}, backup...),
	} {
		if err := db.Restore(u, "-", bytes.NewReader(content)); err == nil {
			t.Errorf("%s was restored", name)
		}
		after, err := os.ReadFile(pathOf(u))
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(after, before) {
			t.Fatalf("%s changed the database", name)
		}
	}
	wantName(t, u, "Mia")
}

// The update script stops the backend first; if it didn't, the restore says so instead of reporting success.
func TestRestoreFailsWhileAnotherHoldsTheDatabase(t *testing.T) {
	u, backup := backedUp(t)
	conn, err := db.Open(u)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	tx, err := conn.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if _, err := tx.Exec("UPDATE people SET name = 'Nora'"); err != nil {
		t.Fatal(err)
	}
	if err := db.Restore(u, "-", bytes.NewReader(backup)); err == nil {
		t.Error("restored into a locked database")
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	wantName(t, u, "Nora")
}
