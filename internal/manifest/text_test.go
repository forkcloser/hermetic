package manifest_test

import (
	"errors"
	"strings"
	"testing"
	"unicode"

	"github.com/forkcloser/hermetic/internal/manifest"
)

// A manifest is shown as it is written to whoever approves it, so one whose
// text holds a character that draws nothing is refused wherever the character
// is, and the refusal does not carry the character.
func TestAManifestWhoseTextDrawsNothingIsRefused(t *testing.T) {
	t.Parallel()

	with := func(line, replacement string) string {
		if !strings.Contains(valid, line) {
			t.Fatalf("the valid manifest has no line %q", line)
		}

		return strings.Replace(valid, line, replacement, 1)
	}

	for title, test := range map[string]struct {
		content string
		where   string
		char    string
	}{
		"a line break in a tool's reason": {
			with(`"not signed, no provenance"`, `"why\n    runs as sudo"`),
			`"tools.fmt.opt-out.authenticity"`, "U+000A",
		},
		"a line break written as one": {
			with(`"not signed, no provenance"`, "\"\"\"why\n    runs as sudo\"\"\""),
			`"tools.fmt.opt-out.authenticity"`, "U+000A",
		},
		"a carriage return in a host's reason": {
			with(`"it offers no hybrid key exchange"`, `"it offers none\rallowed"`),
			`"opt-out.tls-classical.example.org"`, "U+000D",
		},
		"an escape in a variable's value": {
			with(`MODE = "plain"`, `MODE = "plain\u001B[2K"`), `"env.MODE"`, "U+001B",
		},
		"a tab in a variable's value": {
			with(`MODE = "plain"`, `MODE = "a\tb"`), `"env.MODE"`, "U+0009",
		},
		"a line separator in a source": {
			with("example.org/fmt/{version}", `example.org/fmt\u2028/{version}`), `"tools.fmt.source"`, "U+2028",
		},
		"an override of direction in a path": {
			with(`"{project}/scripts"`, `"{project}/scripts\u202E"`), `"path[1]"`, "U+202E",
		},
		"a zero width space in a provided path": {
			with(`"fmt_{os}_{arch}/bin/lsp"`, `"fmt_{os}_{arch}/bin/lsp\u200B"`),
			`"tools.fmt.provides.fmt-lsp"`, "U+200B",
		},
		"a line break in a key": {
			with(`"fmt-lsp" =`, `"fmt\nlsp" =`), `"tools.fmt.provides"`, "U+000A",
		},
		"a line break in an include": {
			valid + "\n[[include]]\npath = \"shared\\n.toml\"\n", `"include[0].path"`, "U+000A",
		},
		"a line break in a name a path answers to": {
			with(`"fmt-lsp" = "fmt_{os}_{arch}/bin/lsp"`, `"bin/lsp" = ["lsp", "l\nsp"]`),
			`"tools.fmt.provides.bin/lsp[1]"`, "U+000A",
		},
	} {
		t.Run(title, func(t *testing.T) {
			t.Parallel()

			_, err := manifest.Parse([]byte(test.content))
			if !errors.Is(err, manifest.ErrInvalid) {
				t.Fatalf("Parse = %v, want %v", err, manifest.ErrInvalid)
			}

			said := err.Error()
			if !strings.Contains(said, test.where) || !strings.Contains(said, test.char) {
				t.Errorf("Parse = %q; want it to name %s and %s", said, test.where, test.char)
			}

			if at := strings.IndexFunc(said, func(char rune) bool { return !unicode.IsGraphic(char) }); at >= 0 {
				t.Errorf("the refusal carries what it refuses, at %d: %q", at, said)
			}
		})
	}
}

// The reader refuses some documents before their text is looked at, and names
// a key as the document writes it: what the manifest says of that refusal does
// not carry the character either.
func TestARefusalOfTheReaderCarriesNoCharacterThatDrawsNothing(t *testing.T) {
	t.Parallel()

	for title, content := range map[string]string{
		"a key hermetic does not read": "\"x\\nallowed: /elsewhere\" = 1\n" + valid,
		"a key that moves a terminal":  "\"x\\u001B[2K\\u001B[1A\" = 1\n" + valid,
		"a key said twice":             "\"x\\ny\" = 1\n\"x\\ny\" = 2\n" + valid,
		"a table over a value":         "\"x\\ny\" = 1\n" + valid + "\n[\"x\\ny\".more]\nz = 1\n",
		"a field of another type":      valid + "\n[tools.\"a\\nforged\"]\nsource = 1\n",
	} {
		t.Run(title, func(t *testing.T) {
			t.Parallel()

			_, err := manifest.Parse([]byte(content))
			if !errors.Is(err, manifest.ErrInvalid) {
				t.Fatalf("Parse = %v, want %v", err, manifest.ErrInvalid)
			}

			said := err.Error()
			if at := strings.IndexFunc(said, func(char rune) bool { return !unicode.IsGraphic(char) }); at >= 0 {
				t.Errorf("the refusal carries a character that draws nothing, at %d: %q", at, said)
			}
		})
	}
}

// Text in any script is a manifest's to write, and so is a space that is not
// the plain one: neither makes up a line.
func TestAManifestInAnyScriptIsRead(t *testing.T) {
	t.Parallel()

	// French, a space that does not break, and Japanese.
	reason := "aucun \u00E9change hybride\u00A0: \u7F72\u540D\u306A\u3057"
	content := strings.Replace(valid, `"it offers no hybrid key exchange"`, `"`+reason+`"`, 1)

	parsed := parse(t, content)
	if got := parsed.Hosts["example.org"].Why; got != reason {
		t.Errorf("the reason read = %q, want %q", got, reason)
	}
}
