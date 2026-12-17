// Package pytext has Python's string operations the rules rely on: names and their keys in the database were made by
// the Python backend before this one, and Go's own operations differ in places.
package pytext

import (
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/cases"
)

// isSpace is Python's whitespace: Go's unicode.IsSpace lacks the separators U+001C..U+001F.
func isSpace(r rune) bool { return unicode.IsSpace(r) || r >= 0x1c && r <= 0x1f }

// Strip is Python's str.strip(): Python's whitespace trimmed from both ends.
func Strip(s string) string { return strings.TrimFunc(s, isSpace) }

// isCherokeeCapital: in Cherokee Unicode folds the small letters to the capitals, and so the capitals stay;
// golang.org/x/text folds the small ones so, but the capitals the other way.
func isCherokeeCapital(r rune) bool { return r >= 0x13a0 && r <= 0x13f5 }

// Casefold is Python's str.casefold(). A cases.Caser keeps state, so each call has its own.
func Casefold(s string) string {
	fold := cases.Fold()
	if !strings.ContainsFunc(s, isCherokeeCapital) {
		return fold.String(s)
	}
	var out strings.Builder
	for _, r := range s {
		if isCherokeeCapital(r) {
			out.WriteRune(r)
		} else {
			out.WriteString(fold.String(string(r)))
		}
	}
	return out.String()
}

// Len is Python's len() of a str: code points, as the limits count them.
func Len(s string) int { return utf8.RuneCountInString(s) }

// NameKey is what makes two names the same person's: case and surrounding spaces don't count.
func NameKey(name string) string { return Casefold(Strip(name)) }
