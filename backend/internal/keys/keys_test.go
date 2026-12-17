package keys

import (
	"bytes"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
)

// publicTestKey is a key the Python backend made (auth/testdata/PUBLIC-TEST-KEY.pem). It is for tests only, and public.
func publicTestKey(t *testing.T) []byte {
	t.Helper()
	content, err := os.ReadFile("../auth/testdata/PUBLIC-TEST-KEY.pem")
	if err != nil {
		t.Fatal(err)
	}
	return content
}

func load(t *testing.T, dir string) *Key {
	t.Helper()
	key, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	return key
}

func TestKeyMadeOnceAndKept(t *testing.T) {
	// The folder is made too
	dir := filepath.Join(t.TempDir(), "data")
	made := load(t, dir)
	info, err := os.Stat(filepath.Join(dir, File))
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Errorf("mode %o, want 600", info.Mode().Perm())
	}
	// A restart reads the same key
	again := load(t, dir)
	if !again.Private.Equal(made.Private) || again.ID != made.ID {
		t.Errorf("the key %s became %s", made.ID, again.ID)
	}
	if other := load(t, t.TempDir()); other.ID == made.ID {
		t.Error("two hubs have one key")
	}
	// Nothing is left of the temporary file
	files, err := os.ReadDir(dir)
	if err != nil || len(files) != 1 {
		t.Errorf("%v, %v; want only the key", files, err)
	}
}

// A start killed while it made the key leaves its temporary file, with a private key in it.
func TestLeftoversOfAKilledStartAreRemoved(t *testing.T) {
	names := func(dir string) (names []string) {
		t.Helper()
		files, err := os.ReadDir(dir)
		if err != nil {
			t.Fatal(err)
		}
		for _, file := range files {
			names = append(names, file.Name())
		}
		return names
	}
	leave := func(dir string, names ...string) {
		t.Helper()
		for _, name := range names {
			if err := os.WriteFile(filepath.Join(dir, name), []byte("half a key"), 0o600); err != nil {
				t.Fatal(err)
			}
		}
	}
	// Also in a folder whose name looks like a pattern
	dir := filepath.Join(t.TempDir(), "data[1]")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	others := []string{".signing-key.pem", "hub.db", "my.signing-key.pem-1", "signing-key.pem-backup"}
	want := append(slices.Clone(others), File)
	slices.Sort(want)
	leave(dir, append(others, ".signing-key.pem-123", ".signing-key.pem-456")...)
	made := load(t, dir)
	if got := names(dir); !slices.Equal(got, want) {
		t.Errorf("after the key was made: %q, want %q", got, want)
	}
	// Also with a key that is there already; it stays
	leave(dir, ".signing-key.pem-789")
	if again := load(t, dir); again.ID != made.ID {
		t.Errorf("the key %s became %s", made.ID, again.ID)
	}
	if got := names(dir); !slices.Equal(got, want) {
		t.Errorf("at the next start: %q, want %q", got, want)
	}
}

// Two starts at once on one folder: whichever is second takes the first one's key.
func TestTwoStartsMakeOneKey(t *testing.T) {
	dir := t.TempDir()
	ids := make([]string, 8)
	var wg sync.WaitGroup
	for i := range ids {
		wg.Go(func() {
			if key, err := Load(dir); err != nil {
				t.Error(err)
			} else {
				ids[i] = key.ID
			}
		})
	}
	wg.Wait()
	for _, id := range ids {
		if id != ids[0] {
			t.Fatalf("different keys: %v", ids)
		}
	}
}

// The file is the one Python writes, so either backend can read the other's.
func TestTheFileIsAsPythons(t *testing.T) {
	dir := t.TempDir()
	_, pythons, found := bytes.Cut(publicTestKey(t), []byte("-----BEGIN"))
	if !found {
		t.Fatal("no PEM in the test key")
	}
	pythons = append([]byte("-----BEGIN"), pythons...)
	if err := os.WriteFile(filepath.Join(dir, File), pythons, 0o600); err != nil {
		t.Fatal(err)
	}
	written, err := encode(load(t, dir).Private)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(written, pythons) {
		t.Error("Go writes the same key differently")
	}
}

func TestABrokenKeyFileStopsTheStart(t *testing.T) {
	whole := publicTestKey(t)
	rsaKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.MarshalPKCS8PrivateKey(rsaKey)
	if err != nil {
		t.Fatal(err)
	}
	for name, content := range map[string][]byte{
		"an empty file": {},
		"half a PEM":    whole[:len(whole)-50],
		"an RSA key":    pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}),
		"no key in it":  pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: []byte("none")}),
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, File)
			if err := os.WriteFile(path, content, 0o600); err != nil {
				t.Fatal(err)
			}
			if _, err := Load(dir); err == nil || !strings.Contains(err.Error(), "signing-key.pem") {
				t.Errorf("%v, want an error naming signing-key.pem", err)
			}
			if after, err := os.ReadFile(path); err != nil || !bytes.Equal(after, content) {
				t.Errorf("the file was changed (%v)", err)
			}
		})
	}
}

// A file that is there but can't be read is no missing one.
func TestAnUnreadableKeyIsNotReplaced(t *testing.T) {
	dir := t.TempDir()
	if err := os.Symlink(filepath.Join(dir, "gone.pem"), filepath.Join(dir, File)); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(dir); err == nil || !strings.Contains(err.Error(), File) {
		t.Errorf("%v, want an error naming %s", err, File)
	}
}
