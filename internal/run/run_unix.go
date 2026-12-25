//go:build unix

package run

import (
	"fmt"
	"os"
	"syscall"
)

// Command runs argv in an environment, in the form of [os.Environ]: the command is
// looked up with [Look], then takes this process's place, with its standard
// streams and working directory. Command returns only when the command could not
// be started.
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
	if err := syscall.Exec(file, argv, environ); err != nil {
		return fmt.Errorf("run %s: %w", file, err)
	}

	return nil
}

// Exited is the exit status an error of [Command] carries, when it is that of a
// command that ran: never here, where a command that runs takes the process.
func Exited(error) (int, bool) {
	return 0, false
}

// handed reports whether the process of a number handed over to this one with
// nothing between: here a command takes the place of the process that runs
// it, and keeps its number.
func handed(by int) bool {
	return by == os.Getpid()
}
