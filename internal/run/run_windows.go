//go:build windows

package run

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"syscall"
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

	return File(file, argv, environ)
}

// File runs a file as [Command] does, under the name argv gives it: a command
// may be called by a name that is not its file's.
func File(file string, argv, environ []string) error {
	// #nosec G204 -- running the command it was given is what this function is for.
	child := &exec.Cmd{Path: file, Args: argv, Env: environ, Stdin: os.Stdin, Stdout: os.Stdout, Stderr: os.Stderr}

	// The console sends its events (Ctrl+C, Ctrl+Break, its closing) to every
	// process attached to it, the command included. Left alone, this process
	// would end at the first, before a command that handles it: it outlives
	// them, so that what they mean is the command's to say, and its status the
	// one returned.
	events := make(chan os.Signal, 1)
	signal.Notify(events, os.Interrupt, syscall.SIGTERM)

	defer signal.Stop(events)

	err := child.Run()

	if exit, ran := errors.AsType[*exec.ExitError](err); ran {
		return &ExitError{Code: exit.ExitCode()}
	}

	if err != nil {
		return fmt.Errorf("run %s: %w", file, err)
	}

	return nil
}

// Exited is the exit status an error of [Command] carries, when it is that of a
// command that ran.
func Exited(err error) (int, bool) {
	if exit, ran := errors.AsType[*ExitError](err); ran {
		return exit.Code, true
	}

	return 0, false
}

// handed reports whether the process of a number handed over to this one with
// nothing between: here a command is a child of the process that runs it,
// which waits for it.
func handed(by int) bool {
	return by == os.Getppid()
}
