package tooltest_test

import (
	"bytes"
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/forkcloser/hermetic/internal/tooltest"
)

const script = `#!/bin/sh
echo "MODE=$MODE TOKEN=${TOKEN:-unset} EMPTY=${EMPTY:-none}"
echo greet v1.0.0
exit "${STATUS:-0}"
`

func TestACompiledProgramDoesWhatItsScriptSays(t *testing.T) {
	t.Parallel()

	program := filepath.Join(t.TempDir(), "greet"+tooltest.Exe())
	tooltest.Write(t, program, tooltest.Compiled(t, script))

	command := exec.CommandContext(t.Context(), program)
	command.Env = []string{"MODE=plain", "EMPTY=", "STATUS=7"}

	said, err := command.Output()

	exit, exited := errors.AsType[*exec.ExitError](err)
	if !exited || exit.ExitCode() != 7 {
		t.Fatalf("the program exited %v, want 7", err)
	}

	if want := "MODE=plain TOKEN=unset EMPTY=none\ngreet v1.0.0\n"; string(said) != want {
		t.Errorf("the program said %q, want %q", said, want)
	}

	if other := tooltest.Compiled(t, "#!/bin/sh\n"); bytes.Equal(other, tooltest.Compiled(t, script)) {
		t.Error("two scripts made one file")
	}
}

func TestACompiledProgramSaysWhatItWasStartedAs(t *testing.T) {
	t.Parallel()

	program := filepath.Join(t.TempDir(), "show"+tooltest.Exe())
	tooltest.Write(t, program, tooltest.Compiled(t, "#!/bin/sh\necho \"$0\"\n"))

	command := &exec.Cmd{Path: program, Args: []string{"another"}}

	said, err := command.Output()
	if err != nil || string(said) != "another\n" {
		t.Errorf("the program, started as another, said %q (%v)", said, err)
	}
}

// Linux refuses to run a file that is open for writing, and a child started
// by another test while this one writes holds the file open: many tests write
// and start at once here, as the tests of a package do.
func TestAProgramWrittenIsStartedAtOnce(t *testing.T) {
	t.Parallel()

	const writers, rounds = 8, 25

	dir := t.TempDir()
	program := tooltest.Program(t, "#!/bin/sh\nexit 0\n")

	// A writer is a test of its own, so that one whose write fails ends, and
	// says so, on its own goroutine.
	for writer := range writers {
		t.Run(fmt.Sprintf("writer-%d", writer), func(t *testing.T) {
			t.Parallel()

			for round := range rounds {
				file := filepath.Join(dir, fmt.Sprintf("program-%d-%d%s", writer, round, tooltest.Exe()))
				tooltest.Write(t, file, program)

				if err := exec.CommandContext(t.Context(), file).Run(); err != nil {
					t.Fatalf("%s: %v", filepath.Base(file), err)
				}
			}
		})
	}
}
