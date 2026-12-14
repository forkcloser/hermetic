package run_test

import (
	"bufio"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"

	"github.com/forkcloser/hermetic/internal/tooltest"
)

// The console interrupts every process attached to it. A command that handles
// the interrupt goes on, and whoever ran it must still be there to return its
// status.
func TestACommandThatHandlesAnInterruptIsWaitedFor(t *testing.T) {
	t.Parallel()

	program := filepath.Join(t.TempDir(), "patient.exe")
	if err := os.WriteFile(
		program,
		tooltest.Compiled(t, "await ready\necho interrupted\nexit 3\n"),
		0o755,
	); err != nil {
		t.Fatal(err)
	}

	command := exec.CommandContext(t.Context(), os.Args[0], program)

	command.Env = append(os.Environ(), asCommand+"=1")
	// Its own group: the interrupt is for it and its command, not for the tests.
	command.SysProcAttr = &syscall.SysProcAttr{CreationFlags: syscall.CREATE_NEW_PROCESS_GROUP}

	output, err := command.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}

	if err = command.Start(); err != nil {
		t.Fatal(err)
	}

	said := bufio.NewReader(output)

	line, err := said.ReadString('\n')
	if err != nil || line != "ready\n" {
		t.Fatalf("before the interrupt, the command said %q, %v", line, err)
	}

	const ctrlBreak = 1

	generate := syscall.NewLazyDLL("kernel32.dll").NewProc("GenerateConsoleCtrlEvent")
	if sent, _, refused := generate.Call(ctrlBreak, uintptr(command.Process.Pid)); sent == 0 {
		t.Fatalf("interrupt the group: %v", refused)
	}

	rest, err := io.ReadAll(said)
	if err != nil {
		t.Fatal(err)
	}

	exit, exited := errors.AsType[*exec.ExitError](command.Wait())
	if string(rest) != "interrupted\n" || !exited || exit.ExitCode() != 3 {
		t.Errorf("after the interrupt, the command said %q and its runner exited %v; want its own 3", rest, exit)
	}
}
