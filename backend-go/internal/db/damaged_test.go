package db

import (
	"os"
	"path/filepath"
	"testing"
)

// An empty file would start as a new hub, with a new first parent: a restore that fails midway puts the old content back.
func TestAFailingReplacementPutsTheDamagedDatabaseBack(t *testing.T) {
	path := filepath.Join(t.TempDir(), "hub.db")
	if err := os.WriteFile(path, []byte("damaged"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := replaceDamaged("sqlite:///"+path, path, filepath.Join(t.TempDir(), "gone.db")); err == nil {
		t.Error("no error without a backup")
	}
	if got, err := os.ReadFile(path); err != nil || string(got) != "damaged" {
		t.Errorf("the database is %q, %v", got, err)
	}
}
