package cli_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/forkcloser/hermetic/internal/cli"
	"github.com/forkcloser/hermetic/internal/manifest"
	"github.com/forkcloser/hermetic/internal/root"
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

	// A caller with nothing to unset, as a sealed one is, is told of a list
	// that holds nothing: a reader goes over it as over the two others. The
	// root's variable alone is sealed on every system: HOME is not on Windows.
	bare := rigged.hermetic([]string{root.HomeVariable + "=" + rigged.home}, "env", "--json")
	if bare.status != 0 || !strings.Contains(bare.stdout, `"unset": []`) {
		t.Errorf("env --json, nothing to unset: %+v", bare)
	}

	for _, refused := range [][]string{{"env", "--shell", "sh"}, {"env", "sh"}} {
		if ran := rigged.hermetic(caller, refused...); ran.status != cli.ExitUsage {
			t.Errorf("%v: %+v; want a usage error", refused, ran)
		}
	}

	// No shell of Windows is known to evaluate what env writes into the seal.
	if runtime.GOOS == "windows" {
		if none := rigged.hermetic(caller, "env"); none.status != cli.ExitFailure || none.stdout != "" ||
			!strings.Contains(none.stderr, "--json") {
			t.Errorf("env, on Windows: %+v; want it refused, and --json named", none)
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
