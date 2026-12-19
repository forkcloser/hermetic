package cli_test

import (
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/forkcloser/hermetic/internal/cli"
	"github.com/forkcloser/hermetic/internal/manifest"
)

// hostProgram is a program every host of these tests has, the command line
// that has it print one word, and a second program of the host, which a
// project that does not name it cannot run.
func hostProgram() (file string, prints []string, other string) {
	if runtime.GOOS == "windows" {
		system32 := os.Getenv("SystemRoot") + `\System32`

		return system32 + `\cmd.exe`, []string{"/c", "echo printed"}, "where"
	}

	return "/bin/sh", []string{"-c", "echo printed"}, "ls"
}

// system rewrites the project's manifest to name these programs of this host,
// and no other.
func (r rig) system(programs map[string]string) {
	r.t.Helper()

	path := filepath.Join(r.project, manifest.Directory, manifest.File)

	content, err := os.ReadFile(path)
	if err != nil {
		r.t.Fatal(err)
	}

	kept, _, _ := strings.Cut(string(content), "\n[system.")

	var written strings.Builder

	written.WriteString(kept + "\n[system." + runtime.GOOS + "]\n")

	for _, name := range slices.Sorted(maps.Keys(programs)) {
		written.WriteString(name + " = '" + programs[name] + "'\n")
	}

	if err = os.WriteFile(path, []byte(written.String()), 0o644); err != nil {
		r.t.Fatal(err)
	}
}

func TestACommandRunsWhatTheProjectNamesOfTheHostAndNothingElse(t *testing.T) {
	t.Parallel()

	file, prints, other := hostProgram()

	rigged := newRig(t)
	rigged.system(map[string]string{"shell": file})
	rigged.must("lock")

	// The caller's PATH has the host's programs; the command's has none of them.
	environ := rigged.environ("PATH=" + os.Getenv("PATH"))

	// A program the project names runs, under the name it gives it.
	ran := rigged.child(environ, append([]string{"exec", "--", "shell"}, prints...)...)
	if ran.status != 0 || strings.TrimSpace(ran.stdout) != "printed" || ran.stderr != "" {
		t.Errorf("exec of a program of the host the project names: %+v", ran)
	}

	if where := strings.TrimSpace(rigged.must("which", "shell")); where != file {
		t.Errorf("which shell = %q, want %q", where, file)
	}

	// One it does not name is not there, by the name the host has it under or
	// any other.
	for _, name := range []string{other, filepath.Base(file)} {
		missing := rigged.child(environ, "exec", "--", name)
		if missing.status != cli.ExitNotFound || !strings.Contains(missing.stderr, "command not found") {
			t.Errorf("exec of %s, which the project does not name: %+v", name, missing)
		}
	}

	// The project's own tool is found as before.
	if greeted := rigged.child(environ, "exec", "--", "greet"); greeted.status != 0 {
		t.Errorf("exec of the project's tool: %+v", greeted)
	}

	// Allow shows what the name runs, and that nothing vouches for it.
	want := "on " + runtime.GOOS + ", shell runs the host's " + file + ", which nothing vouches for\n"
	if shown := rigged.hermetic(rigged.environ(), "allow"); !strings.Contains(shown.stdout, want) {
		t.Errorf("allow does not say %q:\n%s", want, shown.stdout)
	}
}

func TestAProgramTheHostLacksOrAToolProvidesIsRefused(t *testing.T) {
	t.Parallel()

	file, _, _ := hostProgram()
	gone := filepath.Join(filepath.Dir(file), "no-such-program-of-the-host")

	for title, test := range map[string]struct {
		programs map[string]string
		says     []string
	}{
		"a file the host lacks": {
			map[string]string{"gone": gone},
			[]string{"no such program on this host", "system." + runtime.GOOS + ".gone"},
		},
		"a directory": {
			map[string]string{"bin": filepath.Dir(file)},
			[]string{"no such program on this host", "is not a file"},
		},
		"a name a tool provides": {
			map[string]string{"greet": file},
			[]string{"greet", "system." + runtime.GOOS + ".greet"},
		},
	} {
		rigged := newRig(t)
		rigged.system(test.programs)
		rigged.must("lock")

		// The whole environment is refused, the project's own tool with it: a
		// script would find the program missing halfway.
		ran := rigged.child(rigged.environ(), "exec", "--", "greet")
		if ran.status != cli.ExitFailure || ran.stdout != "" {
			t.Errorf("%s: %+v, want a failure", title, ran)
		}

		for _, say := range test.says {
			if !strings.Contains(ran.stderr, say) {
				t.Errorf("%s: the error does not name %q: %s", title, say, ran.stderr)
			}
		}
	}
}
