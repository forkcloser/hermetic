package cli_test

import (
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"unicode"

	"github.com/forkcloser/hermetic/internal/manifest"
)

// moved is a rig whose project is in a directory of the name given, under
// the rig's own: a repository names its directories as it likes.
func moved(t *testing.T, rigged rig, name string) rig {
	t.Helper()

	dir := filepath.Join(rigged.project, name)

	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Skipf("no directory can be named %q here: %v", name, err)
	}

	if err := os.Rename(
		filepath.Join(rigged.project, manifest.Directory),
		filepath.Join(dir, manifest.Directory),
	); err != nil {
		t.Fatal(err)
	}

	rigged.project = dir
	rigged.write(rigged.manifestText() + "\n[locations]\nwork = \"{project}/.build/work\"\n")

	return rigged
}

// shape is what a terminal makes of an output but for its words: the lines,
// the columns, and whether anything in it is not drawn.
type shape struct {
	lines, columns int
	undrawn        bool
}

func shapeOf(text string) shape {
	return shape{
		lines:   strings.Count(text, "\n"),
		columns: strings.Count(text, "\t"),
		undrawn: strings.ContainsFunc(text, func(char rune) bool {
			return char != '\n' && char != '\t' && !unicode.IsGraphic(char)
		}),
	}
}

// The lines and the columns a command writes are hermetic's, whatever the
// project's directory is named and whatever the caller names a variable: a
// name that holds a line of hermetic's own adds none.
func TestNoNameMakesUpALineOfACommand(t *testing.T) {
	t.Parallel()

	names := map[string]string{
		"an override of direction": "p\u202Eallowed",
		"a line separator":         "p\u2028allowed: elsewhere, for every working tree of elsewhere",
	}

	// Windows names no file with a control character.
	if runtime.GOOS != "windows" {
		names["a line break"] = "p\nallowed: elsewhere, for every working tree of elsewhere"
		names["a tab"] = "p\tthe caller's"
		names["what moves a terminal"] = "p\x1b[2K\x1b[1A\rallowed"
	}

	commands := [][]string{
		{"allow"},
		{"exec", "--explain"},
		{"locations"},
		{"env"},
		{"list"},
		{"show", "greet"},
		{"disallow"},
	}

	// env writes for no shell of Windows: it is refused there.
	if runtime.GOOS == "windows" {
		commands = slices.DeleteFunc(commands, func(command []string) bool { return command[0] == "env" })
	}

	plain := moved(t, newRig(t), "plain")
	plain.must("lock")

	want := map[string][2]shape{}

	for _, command := range commands {
		said := plain.hermetic(plain.environ("LC_PLAIN=1"), command...)
		want[command[0]] = [2]shape{shapeOf(said.stdout), shapeOf(said.stderr)}

		if said.status != 0 || want[command[0]][0].undrawn || want[command[0]][1].undrawn {
			t.Fatalf("%v, in a directory of a plain name: %+v", command, said)
		}
	}

	for title, name := range names {
		t.Run(title, func(t *testing.T) {
			t.Parallel()

			rigged := moved(t, newRig(t), name)
			rigged.must("lock")

			caller := rigged.environ("LC_" + name + "=1")

			for _, command := range commands {
				said := rigged.hermetic(caller, command...)

				// What env writes is for a shell to read, each value between
				// quotes: a shell takes it whole, and it is not looked at here.
				got := [2]shape{shapeOf(said.stdout), shapeOf(said.stderr)}
				if command[0] == "env" {
					got[0] = want["env"][0]
				}

				if said.status != 0 || got != want[command[0]] {
					t.Errorf("%v wrote %+v; in a directory of a plain name %+v:\n%s%s",
						command, got, want[command[0]], said.stdout, said.stderr)
				}
			}
		})
	}
}

// A link setup could not make is said on a row of its own, whatever the root
// is named: the error names the link by its path.
func TestSetupSaysALinkItCouldNotMakeOnARow(t *testing.T) {
	t.Parallel()

	if runtime.GOOS == "windows" {
		t.Skip("Windows names no file with a line break, and keeps no directory from being written to by its mode")
	}

	rows := func(name string) int {
		rigged := newRig(t)
		rigged.home = filepath.Join(rigged.home, name)

		if err := os.Mkdir(rigged.home, 0o755); err != nil {
			t.Fatal(err)
		}

		rigged.must("lock")

		links := filepath.Join(rigged.home, "bin")

		// A link that leads elsewhere is one setup makes again.
		astray(t, filepath.Join(links, "greet"))

		if err := os.Chmod(links, 0o555); err != nil {
			t.Fatal(err)
		}

		t.Cleanup(func() { _ = os.Chmod(links, 0o755) })

		failed := rigged.hermetic(rigged.environ("PATH="+links), "setup")
		if failed.status == 0 || shapeOf(failed.stderr).undrawn {
			t.Errorf("setup, with a links directory nothing can be written to: %+v", failed)
		}

		return strings.Count(failed.stderr, "\n")
	}

	plain, named := rows("plain"), rows("r\nerror, make every link again in elsewhere")
	if plain != named || plain < 2 {
		t.Errorf("setup wrote %d rows in a root of a plain name, and %d in one whose name holds a line", plain, named)
	}
}

// The same of the root's directory, which the caller names: root and doctor
// write it among their own words.
func TestNoNameOfARootMakesUpALineOfACommand(t *testing.T) {
	t.Parallel()

	names := map[string]string{
		"an override of direction": "r\u202Ecache",
		"a line separator":         "r\u2028cache\u2028elsewhere",
	}

	if runtime.GOOS != "windows" {
		names["a line break and a tab"] = "r\ncache\t" + "elsewhere"
		names["what moves a terminal"] = "r\x1b[2K\x1b[1A\rcache"
	}

	commands := [][]string{{"root"}, {"doctor"}, {"locations"}, {"exec", "--explain"}}

	under := func(t *testing.T, name string) rig {
		t.Helper()

		rigged := moved(t, newRig(t), "plain")
		rigged.home = filepath.Join(rigged.home, name)

		if err := os.Mkdir(rigged.home, 0o755); err != nil {
			t.Skipf("no directory can be named %q here: %v", name, err)
		}

		rigged.must("lock")

		return rigged
	}

	plain := under(t, "plain")
	want := map[string][2]shape{}

	for _, command := range commands {
		said := plain.hermetic(plain.environ("PATH="+filepath.Join(plain.home, "bin")), command...)
		want[command[0]] = [2]shape{shapeOf(said.stdout), shapeOf(said.stderr)}

		if said.status != 0 || want[command[0]][0].undrawn || want[command[0]][1].undrawn {
			t.Fatalf("%v, under a root of a plain name: %+v", command, said)
		}
	}

	for title, name := range names {
		t.Run(title, func(t *testing.T) {
			t.Parallel()

			rigged := under(t, name)

			for _, command := range commands {
				said := rigged.hermetic(rigged.environ("PATH="+filepath.Join(rigged.home, "bin")), command...)

				if got := [2]shape{
					shapeOf(said.stdout),
					shapeOf(said.stderr),
				}; said.status != 0 ||
					got != want[command[0]] {
					t.Errorf("%v wrote %+v; under a root of a plain name %+v:\n%s%s",
						command, got, want[command[0]], said.stdout, said.stderr)
				}
			}
		})
	}
}
