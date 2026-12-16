package db

import (
	"os"
	"path/filepath"
	"testing"
)

// An empty file would start as a new hub, with a new first parent: a restore that fails midway puts the old content back.
func TestAFailingReplacementPutsTheDamagedDatabaseBack(t *testing.T) {
	path := filepath.Join(t.TempDir(), "hub.db")
	// What belongs to it comes back with it
	contents := map[string]string{"": "damaged", "-journal": "its journal", "-wal": "its log"}
	for suffix, content := range contents {
		if err := os.WriteFile(path+suffix, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	aside := filepath.Join(t.TempDir(), "aside")
	if err := copyCompanions(aside, path); err != nil {
		t.Fatal(err)
	}
	if err := replaceDamaged("sqlite:///"+path, path, filepath.Join(t.TempDir(), "gone.db"), aside); err == nil {
		t.Error("no error without a backup")
	}
	for suffix, content := range contents {
		if got, err := os.ReadFile(path + suffix); err != nil || string(got) != content {
			t.Errorf("hub.db%s is %q, %v; want %q", suffix, got, err, content)
		}
	}
}
