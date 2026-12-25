package tooltest_test

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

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

	var said bytes.Buffer

	command.Stdout = &said

	err := tooltest.Run(command)

	exit, exited := errors.AsType[*exec.ExitError](err)
	if !exited || exit.ExitCode() != 7 {
		t.Fatalf("the program exited %v, want 7", err)
	}

	if want := "MODE=plain TOKEN=unset EMPTY=none\ngreet v1.0.0\n"; said.String() != want {
		t.Errorf("the program said %q, want %q", said.String(), want)
	}

	if other := tooltest.Compiled(t, "#!/bin/sh\n"); bytes.Equal(other, tooltest.Compiled(t, script)) {
		t.Error("two scripts made one file")
	}
}

func TestACompiledProgramSaysWhatItWasStartedAs(t *testing.T) {
	t.Parallel()

	program := filepath.Join(t.TempDir(), "show"+tooltest.Exe())
	tooltest.Write(t, program, tooltest.Compiled(t, "#!/bin/sh\necho \"$0\"\n"))

	var said bytes.Buffer

	command := &exec.Cmd{Path: program, Args: []string{"another"}, Stdout: &said}

	if err := tooltest.Run(command); err != nil || said.String() != "another\n" {
		t.Errorf("the program, started as another, said %q (%v)", said.String(), err)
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

				if err := tooltest.Run(exec.CommandContext(t.Context(), file)); err != nil {
					t.Fatalf("%s: %v", filepath.Base(file), err)
				}
			}
		})
	}
}

// What holds Writing writes as a command of hermetic's does, with no word to
// the system of the children being started: many tests write that way and
// start at once here, and none is refused its program.
func TestAProgramWrittenUnderWritingIsStartedAtOnce(t *testing.T) {
	t.Parallel()

	const writers, rounds = 8, 25

	dir := t.TempDir()
	program := tooltest.Program(t, "#!/bin/sh\nexit 0\n")

	for writer := range writers {
		t.Run(fmt.Sprintf("writer-%d", writer), func(t *testing.T) {
			t.Parallel()

			for round := range rounds {
				file := filepath.Join(dir, fmt.Sprintf("program-%d-%d%s", writer, round, tooltest.Exe()))
				written := tooltest.Writing()
				err := os.WriteFile(file, program, 0o755)

				written()

				if err != nil {
					t.Fatal(err)
				}

				if err := tooltest.Run(exec.CommandContext(t.Context(), file)); err != nil {
					t.Fatalf("%s: %v", filepath.Base(file), err)
				}
			}
		})
	}
}

// Run starts no child while a program is being written: it waits for what
// holds Writing, and runs its child once that ends.
func TestRunStartsNoChildWhileAProgramIsWritten(t *testing.T) {
	t.Parallel()

	file := filepath.Join(t.TempDir(), "program"+tooltest.Exe())
	tooltest.Write(t, file, tooltest.Program(t, "#!/bin/sh\nexit 0\n"))

	written := tooltest.Writing()
	ended := make(chan error, 1)

	go func() { ended <- tooltest.Run(exec.CommandContext(t.Context(), file)) }()

	select {
	case err := <-ended:
		written()
		t.Fatalf("a child ran to its end while a program was being written: %v", err)
	case <-time.After(200 * time.Millisecond):
	}

	written()

	if err := <-ended; err != nil {
		t.Fatal(err)
	}
}

// A compiled program runs a command of its script's where a variable is not
// set, as the shell does for the same line: here itself, by its name, once.
func TestACompiledProgramRunsACommandOnce(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	program := filepath.Join(dir, "again"+tooltest.Exe())
	tooltest.Write(t, program, tooltest.Compiled(t,
		"#!/bin/sh\n[ -n \"$ONCE\" ] || ONCE=1 again\necho \"ran${ONCE:-, the first}\"\n"))

	var said bytes.Buffer

	command := exec.CommandContext(t.Context(), program)

	command.Env = append(os.Environ(), "ONCE=", "PATH="+dir)
	command.Stdout, command.Stderr = &said, &said

	if err := tooltest.Run(command); err != nil || said.String() != "ran1\nran, the first\n" {
		t.Errorf("the program said %q (%v); want itself run once, then its own line", said.String(), err)
	}
}
