package drawn_test

import (
	"errors"
	"fmt"
	"io/fs"
	"strings"
	"testing"

	"github.com/forkcloser/hermetic/internal/drawn"
)

func TestLineWritesWhatIsNotDrawn(t *testing.T) {
	t.Parallel()

	for text, want := range map[string]string{
		"":                           "",
		"plain, with a space":        "plain, with a space",
		"caf\u00E9\u00A0: \u7F72":    "caf\u00E9\u00A0: \u7F72",
		"key x\nallowed: /elsewhere": `key x\nallowed: /elsewhere`,
		"a\tb\rc":                    `a\tb\rc`,
		"x\x1b[2K\x1b[1A":            `x\x1b[2K\x1b[1A`,
		"over\u202Eride\u200B":       `over\u202eride\u200b`,
		"lines\u2028apart":           `lines\u2028apart`,
		"a byte \x9b alone":          "a byte \uFFFD alone",
		`a backslash \n written`:     `a backslash \n written`,
	} {
		if got := drawn.Line(text); got != want {
			t.Errorf("Line(%q) = %q, want %q", text, got, want)
		}
	}
}

func TestErrorIsTheErrorItWraps(t *testing.T) {
	t.Parallel()

	if drawn.Error(nil) != nil {
		t.Error("Error(nil) is an error")
	}

	wrapped := drawn.Error(&fs.PathError{Op: "open", Path: "a\nb", Err: fs.ErrNotExist})

	if got, want := wrapped.Error(), `open a\nb: file does not exist`; got != want {
		t.Errorf("Error = %q, want %q", got, want)
	}

	if !errors.Is(wrapped, fs.ErrNotExist) {
		t.Error("Error hides the error it wraps")
	}
}

var errRefused = errors.New("refused")

func fault(text string) error { return fmt.Errorf("%w: %s", errRefused, text) }

// A row is hermetic's where hermetic joined it, however the join is wrapped,
// and a line break in what a row says is text.
func TestErrorKeepsTheRowsThatWereJoined(t *testing.T) {
	t.Parallel()

	for title, tried := range map[string]struct {
		err  error
		want string
	}{
		"a join": {
			errors.Join(fault("one"), fault("two")),
			"refused: one\nrefused: two",
		},
		"a join, wrapped with what it is of": {
			fmt.Errorf("a/file: %w", errors.Join(fault("one"), fault("two"))),
			"a/file: refused: one\nrefused: two",
		},
		"a join, wrapped twice and beside another error": {
			fmt.Errorf("%w: in %s: %w", errRefused, "a/file", fmt.Errorf("read: %w", errors.Join(fault("one"), fault("two")))),
			"refused: in a/file: read: refused: one\nrefused: two",
		},
		"a join in a join": {
			errors.Join(fault("one"), fmt.Errorf("under: %w", errors.Join(fault("two"), fault("three")))),
			"refused: one\nunder: refused: two\nrefused: three",
		},
		"rows under a head": {
			drawn.Rows(errRefused, "one", "", "three"),
			"refused\none\n\nthree",
		},
		"a line break in a row of a join": {
			fmt.Errorf("a/file: %w", errors.Join(fault("one\nallowed: /elsewhere"), fault("two\x1b[1A"))),
			`a/file: refused: one\nallowed: /elsewhere` + "\n" + `refused: two\x1b[1A`,
		},
		"a line break in what wraps a join": {
			fmt.Errorf("a\nfile: %w", errors.Join(fault("one"), fault("two"))),
			`a\nfile: refused: one` + "\n" + "refused: two",
		},
		"the text of a join, said before it by what wraps it": {
			fmt.Errorf("%s: %w", "refused: one\nrefused: two", errors.Join(fault("one"), fault("two"))),
			`refused: one\nrefused: two: refused: one` + "\n" + "refused: two",
		},
		"two errors wrapped, with a line break written between them": {
			fmt.Errorf("%w said\n%w", fault("one"), fault("two")),
			`refused: one said\nrefused: two`,
		},
		"no join": {
			fault("one\ntwo"),
			`refused: one\ntwo`,
		},
	} {
		wrapped := drawn.Error(tried.err)

		if got := wrapped.Error(); got != tried.want {
			t.Errorf("%s: Error = %q, want %q", title, got, tried.want)
		}

		if !errors.Is(wrapped, errRefused) {
			t.Errorf("%s: Error hides the error it wraps", title)
		}
	}
}

func TestDocumentRefusesATextThatIsNotAllDrawn(t *testing.T) {
	t.Parallel()

	whole := map[string]any{
		"schema": int64(1),
		"tools": map[string]any{
			"caf\u00E9": map[string]any{"reason": "sign\u00A0\u7F72", "paths": []any{"bin/a", "bin/b"}, "frozen": true},
		},
	}
	if err := drawn.Document(whole); err != nil {
		t.Errorf("a document all drawn: %v", err)
	}

	for want, document := range map[string]any{
		`the key "a\nb" holds U+000A`:             map[string]any{"a\nb": int64(1)},
		`"tools": the key "x\u200b" holds U+200B`: map[string]any{"tools": map[string]any{"x\u200B": true}},
		`"tools.x.reason": "a\tb" holds U+0009`: map[string]any{
			"tools": map[string]any{"x": map[string]any{"reason": "a\tb"}},
		},
		`"paths[1]": "b\u2028" holds U+2028`: map[string]any{"paths": []any{"a", "b\u2028"}},
		`"list[0].name": "\x1b[2K" holds U+001B`: map[string]any{
			"list": []any{map[string]any{"name": "\x1b[2K"}},
		},
	} {
		err := drawn.Document(document)
		if err == nil || !strings.HasPrefix(err.Error(), want) {
			t.Errorf("Document = %v, want it to start with %s", err, want)
		}

		if err != nil && strings.ContainsFunc(err.Error(), func(char rune) bool { return !drawn.Is(char) }) {
			t.Errorf("the refusal carries the character: %q", err.Error())
		}
	}
}

type named string

type told struct{ text string }

func (t told) String() string { return t.text }

type counted int

func (counted) String() string { return "the\ncount" }

func TestSprintfHoldsEachValueToItsLineAndItsColumn(t *testing.T) {
	t.Parallel()

	var nobody *told

	for want, got := range map[string]string{
		`A\nB=x\ty` + "\t" + `the\rcaller's, 3 of 2.5: refused: gone\x1b[1A` + "\n": drawn.Sprintf(
			"%s=%s\t%s, %d of %v: %v\n",
			"A\nB", named("x\ty"), told{"the\rcaller's"}, 3, 2.5, fault("gone\x1b[1A"),
		),
		"nothing held\t\n":     drawn.Sprintf("nothing held\t\n"),
		`7 the\ncount`:         drawn.Sprintf("%d %s", counted(7), counted(7)),
		`<nil> <nil>`:          drawn.Sprintf("%v %v", nobody, nil),
		`[a\nb c] a\tb \n`:     drawn.Sprintf("%v %s %c", []string{"a\nb", "c"}, []byte("a\tb"), '\n'),
		`{a\nb} map[k\n:v\t]`:  drawn.Sprintf("%v %v", struct{ text string }{"a\nb"}, map[string]string{"k\n": "v\t"}),
		`"a\nb" [   x\ty] 007`: drawn.Sprintf("%q [%6s] %03d", "a\nb", "x\ty", 7),
	} {
		if got != want {
			t.Errorf("Sprintf = %q, want %q", got, want)
		}
	}
}
