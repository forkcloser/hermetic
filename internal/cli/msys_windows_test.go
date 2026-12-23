//go:build windows

package cli_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A program of the MSYS runtime rewrites the arguments of what it starts that
// is not of the runtime, as the launcher a name is on Windows. Called from the
// bash of Git for Windows, a name of the project whose file is of the runtime
// too receives its arguments as they were written, and one whose file is a
// program of Windows is found all the same.
func TestAProgramOfMSYSCallsANameWithItsArgumentsAsWritten(t *testing.T) {
	t.Parallel()

	programs := filepath.Join(os.Getenv("ProgramFiles"), "Git", "usr", "bin")
	if _, err := os.Stat(filepath.Join(programs, "bash.exe")); err != nil {
		t.Skipf("no Git for Windows on this host: %v", err)
	}

	rigged := newRig(t)

	// printf under another name: by its own, bash would answer for it itself.
	rigged.system(map[string]string{
		"bash": filepath.Join(programs, "bash.exe"),
		"show": filepath.Join(programs, "printf.exe"),
	})
	rigged.must("lock")

	// What awk is given to find a line by: a POSIX path, to the runtime.
	const written = "/^total:/ { print }"

	shown := rigged.child(rigged.environ(), "exec", "--", "bash", "-c", `show '%s\n' '`+written+`'`)
	if shown.status != 0 || shown.stdout != written+"\n" {
		t.Errorf("a program of the runtime, called by bash with %q: %+v", written, shown)
	}

	greeted := rigged.child(rigged.environ(), "exec", "--", "bash", "-c", "greet")
	if greeted.status != 0 || !strings.HasPrefix(greeted.stdout, "MODE=") {
		t.Errorf("a program of Windows, called by bash: %+v", greeted)
	}
}
