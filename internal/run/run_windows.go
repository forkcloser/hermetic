//go:build windows

package run

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
)

// ExitError is the error for a command that ran and exited with a status other
// than zero.
type ExitError struct {
	// Code is the command's exit status.
	Code int
}

func (e *ExitError) Error() string {
	return fmt.Sprintf("exit status %d", e.Code)
}

// Command runs argv in an environment, in the form of [os.Environ]: the command is
// looked up with [Look], then runs as a child with this process's standard streams
// and working directory, since this system cannot replace a process. Its exit
// status, when not zero, is an [ExitError].
func Command(argv, environ []string) error {
	file, err := Look(argv[0], environ)
	if err != nil {
		return err
	}

	// #nosec G204 -- running the command it was given is what this function is for.
	child := &exec.Cmd{Path: file, Args: argv, Env: environ, Stdin: os.Stdin, Stdout: os.Stdout, Stderr: os.Stderr}

	err = child.Run()

	if exit, ran := errors.AsType[*exec.ExitError](err); ran {
		return &ExitError{Code: exit.ExitCode()}
	}

	if err != nil {
		return fmt.Errorf("run %s: %w", file, err)
	}

	return nil
}
