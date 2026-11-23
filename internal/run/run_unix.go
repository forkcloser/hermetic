//go:build unix

package run

import (
	"fmt"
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

	// #nosec G204 -- running the command it was given is what this function is for.
	if err := syscall.Exec(file, argv, environ); err != nil {
		return fmt.Errorf("run %s: %w", file, err)
	}

	return nil
}
