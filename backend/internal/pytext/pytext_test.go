package pytext_test

import (
	"encoding/json"
	"os"
	"testing"
	"unicode"
	"unicode/utf8"

	"github.com/frankandreas/family-hub/backend/internal/pytext"
)

func TestStripAndLenAsPython(t *testing.T) {
	// Python's whitespace has the separators U+001C..U+001F, which Go's unicode.IsSpace does not know
	if got := pytext.Strip("\x1f  Lena \x1c\n"); got != "Lena" {
		t.Errorf("Strip = %q", got)
	}
	// A zero-width space is none for either
	if got := pytext.Strip("​Lena"); got != "​Lena" {
		t.Errorf("Strip = %q", got)
	}
	if got := pytext.Len("Grüße"); got != 5 {
		t.Errorf("Len = %d", got)
	}
}

// Every code point against Python's answers (testdata/dump_casefold.py): the name keys in the database are Python's.
func TestCasefoldAsPython(t *testing.T) {
	raw, err := os.ReadFile("testdata/casefold.json")
	if err != nil {
		t.Fatal(err)
	}
	var python struct{ Folds map[string]string }
	if err := json.Unmarshal(raw, &python); err != nil {
		t.Fatal(err)
	}
	if len(python.Folds) < 1000 {
		t.Fatalf("only %d folds in the file", len(python.Folds))
	}
	for r := rune(0); r <= unicode.MaxRune; r++ {
		if !utf8.ValidRune(r) {
			continue // surrogates: no text has them
		}
		want, changes := python.Folds[string(r)]
		if !changes {
			want = string(r)
		}
		if got := pytext.Casefold(string(r)); got != want {
			t.Errorf("Casefold(%U) = %+q, want %+q", r, got, want)
		}
	}
	for in, want := range map[string]string{"Weiß": "weiss", "WEISS": "weiss", "ΟΔΟΣ": "οδοσ", "İ": "i̇", "WEIß Ꭰꭰ": "weiss ᎠᎠ"} {
		if got := pytext.Casefold(in); got != want {
			t.Errorf("Casefold(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestNameKey(t *testing.T) {
	for name, want := range map[string]string{"Lena": "lena", " Weiß\x1c": "weiss", "Zoë 🌸": "zoë 🌸"} {
		if got := pytext.NameKey(name); got != want {
			t.Errorf("%q: %q, want %q", name, got, want)
		}
	}
}
