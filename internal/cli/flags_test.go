package cli_test

import (
	"slices"
	"strings"
	"testing"

	"github.com/forkcloser/hermetic/internal/cli"
)

// A flag is read wherever it is written: add's usage and the requirements
// write flags after the names. Written last, a flag was taken for a name.
func TestAFlagIsReadWhereverItIsWritten(t *testing.T) {
	t.Parallel()

	rigged := newRig(t)
	rigged.must("lock")
	rigged.must("install")

	for _, command := range []struct {
		name  string
		flags []string
	}{
		{"show", []string{"--json"}},
		{"which", []string{"--json", "--offline"}},
		{"path", []string{"--offline"}},
		{"update", []string{"--offline", "--allow-downgrade"}},
		{"verify", []string{"--no-opt-outs"}},
	} {
		first := rigged.hermetic(
			rigged.environ(),
			slices.Concat([]string{command.name}, command.flags, []string{"greet"})...,
		)
		last := rigged.hermetic(rigged.environ(), slices.Concat([]string{command.name, "greet"}, command.flags)...)

		between := rigged.hermetic(rigged.environ(),
			slices.Concat([]string{command.name}, command.flags[:1], []string{"greet"}, command.flags[1:])...)

		if last != first || between != first {
			t.Errorf("%s greet, with %v first: %+v\nlast: %+v\nbetween: %+v", command.name, command.flags, first,
				last, between)
		}
	}

	// After "--" nothing is a flag, whatever comes after it.
	for _, line := range [][]string{{"show", "--", "--json"}, {"show", "--", "greet", "--json"}} {
		named := rigged.hermetic(rigged.environ(), line...)
		if named.status == 0 || named.stdout != "" || !strings.Contains(named.stderr, "--json") {
			t.Errorf("%v: %+v; want --json taken for a name, and refused as one", line, named)
		}
	}

	// A command exec runs has its own flags: exec reads those before it alone.
	caller := rigged.environ("PATH=/usr/bin:/bin")
	want := outcome{0, "MODE=plain WHERE=" + rigged.project + " GOFLAGS=unset TOKEN=unset SECRET=unset\n", ""}

	for _, line := range [][]string{
		{"exec", "greet", "--explain", "--offline"},
		{"exec", "--offline", "greet", "--explain"},
		{"exec", "--", "greet", "--offline"},
	} {
		if ran := rigged.child(caller, line...); ran != want {
			t.Errorf("%v: %+v; want %+v", line, ran, want)
		}
	}

	if unknown := rigged.hermetic(rigged.environ(), "show", "greet", "--bogus"); unknown.status != cli.ExitUsage {
		t.Errorf("show greet --bogus: %+v; want a usage error", unknown)
	}
}
