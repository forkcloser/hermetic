package cli_test

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/forkcloser/hermetic/internal/cli"
	"github.com/forkcloser/hermetic/internal/manifest"
)

// envSaid is what env --json writes.
type envSaid struct {
	Schema int               `json:"schema"`
	Set    map[string]string `json:"set"`
	Pass   []string          `json:"pass"`
	Unset  []string          `json:"unset"`
}

// quoting makes the project of a rig set a value a shell must quote.
func quoting(t *testing.T, rigged rig) {
	t.Helper()

	written := filepath.Join(rigged.project, manifest.Directory, manifest.File)

	content, err := os.ReadFile(written)
	if err != nil {
		t.Fatal(err)
	}

	quoted := strings.Replace(string(content), `MODE = "plain"`, `MODE = "it's \\ plain"`, 1)
	if quoted == string(content) {
		t.Fatal("the manifest of the rig does not set MODE as this test expects")
	}

	if err = os.WriteFile(written, []byte(quoted), 0o644); err != nil {
		t.Fatal(err)
	}
}

// env writes what turns its caller's environment into the sealed one: what
// to unset, what to set, and nothing of what the seal passes, whose values
// may be secrets.
func TestEnvWritesWhatSealsAShell(t *testing.T) {
	t.Parallel()

	rigged := newRig(t)
	quoting(t, rigged)
	rigged.must("lock")

	caller := rigged.environ("TOKEN=secret", "SECRET=not asked for", "GOFLAGS=-mod=mod", "PATH=/opt/elsewhere/bin")

	asData := rigged.hermetic(caller, "env", "--json")
	if asData.status != 0 {
		t.Fatalf("env --json: %+v", asData)
	}

	var said envSaid

	if err := json.Unmarshal([]byte(asData.stdout), &said); err != nil {
		t.Fatalf("env --json: %v\n%s", err, asData.stdout)
	}

	if said.Set["MODE"] != `it's \ plain` || said.Set["HERMETIC_HOME"] != rigged.home ||
		!slices.Contains(said.Pass, "TOKEN") || !slices.Contains(said.Unset, "SECRET") ||
		!slices.Contains(said.Unset, "GOFLAGS") || slices.Contains(said.Unset, "TOKEN") {
		t.Errorf("env --json = %+v", said)
	}

	if strings.Contains(asData.stdout, "secret") {
		t.Errorf("env --json writes a value of the caller's:\n%s", asData.stdout)
	}

	for _, refused := range [][]string{{"env", "--shell", "sh"}, {"env", "sh"}} {
		if ran := rigged.hermetic(caller, refused...); ran.status != cli.ExitUsage {
			t.Errorf("%v: %+v; want a usage error", refused, ran)
		}
	}

	// No shell of Windows is known to evaluate what env writes into the seal.
	if runtime.GOOS == "windows" {
		if none := rigged.hermetic(caller, "env"); none.status != cli.ExitFailure || none.stdout != "(exit 1)\n" ||
			!strings.Contains(none.stderr, "--json") {
			t.Errorf("env, on Windows: %+v; want it refused, a line that fails written, and --json named", none)
		}

		return
	}

	written := rigged.hermetic(caller, "env")
	if written.status != 0 || written.stderr != "" {
		t.Fatalf("env: %+v", written)
	}

	for _, want := range []string{
		"unset GOFLAGS\n", "unset SECRET\n", `export MODE='it'\''s \ plain'` + "\n",
		"export HERMETIC_PROJECT='" + rigged.project + "'\n", "export PATH='" + rigged.home,
	} {
		if !strings.Contains(written.stdout, want) {
			t.Errorf("env does not say %q:\n%s", want, written.stdout)
		}
	}

	for _, absent := range []string{"secret", "TOKEN", "/opt/elsewhere", "not asked for", "-mod=mod"} {
		if strings.Contains(written.stdout, absent) {
			t.Errorf("env writes %s, a value or a name it has no use for:\n%s", absent, written.stdout)
		}
	}

	// A variable a shell cannot name stays, and env says so.
	left := rigged.hermetic(append([]string{"odd.name=kept"}, caller...), "env")
	if left.status != 0 || strings.Contains(left.stdout, "odd.name") ||
		left.stderr != "a shell cannot unset a variable of these names, and they stay: odd.name\n" {
		t.Errorf("env, with a variable a shell cannot name: %+v", left)
	}
}

// A shell that evaluates what env writes runs the project's tools as exec
// does: what it had and the seal does not pass is gone.
func TestAShellThatEvaluatesEnvIsSealed(t *testing.T) {
	t.Parallel()

	if runtime.GOOS == "windows" {
		t.Skip("the shell this test evaluates in is sh")
	}

	rigged := newRig(t)
	quoting(t, rigged)
	rigged.must("lock")
	rigged.must("install")

	caller := rigged.environ(
		"TOKEN=secret", "SECRET=not asked for", "GOFLAGS=-mod=mod", "PATH=/usr/bin:/bin", asHermetic+"=1",
	)

	evaluated := run(t, rigged.project, caller, "/bin/sh", "-c", `eval "$("$1" env)" && greet`, "sh", os.Args[0])

	want := "MODE=it's \\ plain WHERE=" + rigged.project + " GOFLAGS=unset TOKEN=secret SECRET=unset\n"
	if evaluated.status != 0 || evaluated.stdout != want {
		t.Errorf("greet, in a shell that evaluated env: %+v; want %q", evaluated, want)
	}
}

// A shell that evaluates what a failed env wrote fails as env did. Nothing
// written is a success there: the shell would go on, under set -e too, with
// the environment it had.
func TestAShellThatEvaluatesAFailedEnvFails(t *testing.T) {
	t.Parallel()

	if runtime.GOOS == "windows" {
		t.Skip("the shell this test evaluates in is sh")
	}

	// A project with no lock has nothing env can seal with.
	rigged := newRig(t)
	caller := rigged.environ("PATH=/usr/bin:/bin", asHermetic+"=1")

	for _, failing := range []struct {
		arguments []string
		status    int
	}{
		{arguments: []string{"env"}, status: cli.ExitStale},
		{arguments: []string{"env", "--offline", "sh"}, status: cli.ExitUsage},
	} {
		written := rigged.hermetic(caller, failing.arguments...)
		if want := fmt.Sprintf("(exit %d)\n", failing.status); written.status != failing.status ||
			written.stdout != want || written.stderr == "" {
			t.Errorf("%v: %+v; want status %d, %q written, and the failure said", failing.arguments, written,
				failing.status, want)
		}
	}

	// What reads data reads the status, and no line of a shell's, wherever
	// the command line says it and whatever else of it cannot be read.
	for _, asData := range [][]string{
		{"env", "--json"},
		{"env", "-json=true", "--offline"},
		{"env", "--bogus", "--json"},
		{"env", "--json", "sh"},
		{"env", "sh", "--json"},
		{"env", "--json=false", "--json"},
		{"env", "--json", "--json=false", "-json=1"},
	} {
		if written := rigged.hermetic(caller, asData...); written.status == 0 || written.stdout != "" {
			t.Errorf("%v: %+v; want a failure and nothing written", asData, written)
		}
	}

	// Saying that data is not asked for is not asking for it, and the last
	// word said is the one that counts, as where the flags are read.
	for _, asWords := range [][]string{
		{"env", "--json=false"},
		{"env", "--json", "--json=false"},
		{"env", "-json", "-json=f"},
		{"env", "--json=true", "--json=0"},
		{"env", "--json", "--offline", "--json=false"},
		{"env", "--json=false", "--", "--json"},
	} {
		written := rigged.hermetic(caller, asWords...)
		if written.status == 0 || written.stdout != fmt.Sprintf("(exit %d)\n", written.status) {
			t.Errorf("%v: %+v; want a failure, and the shell's line with its status", asWords, written)
		}
	}

	// README's two forms. Under -e the one step stops the shell; without it,
	// its status is env's. The second form stops with or without -e.
	const twoCommands = `sealed="$("$1" env)" || exit; eval "$sealed"; echo sealed`

	for _, form := range []struct {
		flags, script string
	}{
		{"-c", `eval "$("$1" env)" && echo sealed`},
		{"-ec", `eval "$("$1" env)"; echo sealed`},
		{"-c", twoCommands},
		{"-ec", twoCommands},
	} {
		evaluated := run(t, rigged.project, caller, "/bin/sh", form.flags, form.script, "sh", os.Args[0])
		if evaluated.status != cli.ExitStale || evaluated.stdout != "" {
			t.Errorf("sh %s %s: %+v; want status %d and nothing run", form.flags, form.script, evaluated,
				cli.ExitStale)
		}
	}

	// Where no hermetic is, nothing writes the line: the one step goes on,
	// which README says, and the second form stops.
	absent := filepath.Join(t.TempDir(), "hermetic")

	for _, flags := range []string{"-c", "-ec"} {
		evaluated := run(t, rigged.project, caller, "/bin/sh", flags, twoCommands, "sh", absent)
		if evaluated.status == 0 || evaluated.stdout != "" {
			t.Errorf("sh %s %s, with no hermetic: %+v; want a failure and nothing run", flags, twoCommands, evaluated)
		}
	}

	// A shell whose directory is gone, or closed to it: where hermetic cannot
	// name its working directory it fails before it reads its command, and
	// where it can, for want of a project.
	// A shell asked for data there writes no line of a shell's either.
	for title, lose := range map[string]string{"removed": `rmdir "$2"`, "closed": `chmod 000 .. .`} {
		for _, then := range []string{`eval "$("$1" env)"`, `"$1" env --json`} {
			parent := filepath.Join(t.TempDir(), "parent")
			lost := filepath.Join(parent, "lost")

			if err := os.MkdirAll(lost, 0o755); err != nil {
				t.Fatal(err)
			}

			// What the test's directory is removed through.
			t.Cleanup(func() {
				_ = os.Chmod(parent, 0o755)
				_ = os.Chmod(lost, 0o755)
			})

			evaluated := run(t, lost, caller, "/bin/sh", "-ec", lose+"; "+then+"; echo sealed", "sh", os.Args[0], lost)
			if evaluated.status == 0 || evaluated.stdout != "" {
				t.Errorf("a directory %s, then %s: %+v; want a failure and nothing written or run", title, then,
					evaluated)
			}
		}
	}
}

// What env says of a variable no shell can unset is one line, whatever the
// caller named the variable.
func TestEnvSaysWhatStaysOnOneLine(t *testing.T) {
	t.Parallel()

	if runtime.GOOS == "windows" {
		t.Skip("env writes for no shell of Windows, and says nothing of a variable there")
	}

	rigged := newRig(t)
	rigged.must("lock")

	caller := rigged.environ("PATH=/opt/elsewhere/bin", "A\nallowed: /elsewhere=1", "B\x1b[1A=2")

	said := rigged.hermetic(caller, "env")
	if said.status != 0 {
		t.Fatalf("env: %+v", said)
	}

	if strings.Count(said.stderr, "\n") != 1 || strings.ContainsRune(said.stderr, '\x1b') ||
		!strings.Contains(said.stderr, `A\nallowed: /elsewhere`) {
		t.Errorf("env said %q; want one line, with the names written as text", said.stderr)
	}
}
