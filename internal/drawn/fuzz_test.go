package drawn_test

import (
	"errors"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/forkcloser/hermetic/internal/drawn"
)

// said is an error that says a text.
type said string

func (s said) Error() string { return string(s) }

// Whatever a manifest, a release or a server says, Line writes one line a
// terminal draws all of: nothing in it moves the cursor, ends the line or is
// not a character. What is drawn already is left as it is, so a line written
// twice is the line.
func FuzzLineIsOneLineATerminalDraws(f *testing.F) {
	for _, seed := range []string{
		"plain, with a space", "key x\nallowed: /elsewhere", "x\x1b[2K\x1b[1A", "over\u202Eride\u200B",
		"lines\u2028apart", "a byte \x9b alone", `a backslash \n written`, "\x00", "\u0085", "\ufeff", "",
	} {
		f.Add(seed)
	}

	f.Fuzz(func(t *testing.T, text string) {
		line := drawn.Line(text)

		if !utf8.ValidString(line) {
			t.Fatalf("Line(%q) = %q, which is no UTF-8", text, line)
		}

		if at := strings.IndexFunc(line, func(char rune) bool { return !drawn.Is(char) }); at >= 0 {
			t.Fatalf("Line(%q) = %q holds a character that is not drawn at %d", text, line, at)
		}

		if again := drawn.Line(line); again != line {
			t.Fatalf("Line(%q) = %q, and written again %q", text, line, again)
		}

		if utf8.ValidString(text) && !strings.ContainsFunc(text, func(char rune) bool { return !drawn.Is(char) }) &&
			line != text {
			t.Fatalf("Line(%q) = %q; want it as it is", text, line)
		}

		// A value held by a format ends no line of it, and an error's rows are
		// the ones that were joined.
		if held := drawn.Sprintf("%s: %q\n", text, text); strings.Count(held, "\n") != 1 {
			t.Fatalf("Sprintf with %q is %q: not one line", text, held)
		}

		joined := drawn.Error(errors.Join(said(text), said("second")))
		if rows := strings.Count(joined.Error(), "\n"); rows != 1 {
			t.Fatalf("an error of two rows, the first %q, is said %q: %d line breaks", text, joined.Error(), rows)
		}
	})
}
