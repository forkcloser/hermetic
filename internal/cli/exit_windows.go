//go:build windows

package cli

import (
	"errors"

	"github.com/forkcloser/hermetic/internal/run"
)

// exitStatus is the exit status an error carries, when it is that of a command
// that ran.
func exitStatus(err error) (int, bool) {
	if exit, ran := errors.AsType[*run.ExitError](err); ran {
		return exit.Code, true
	}

	return 0, false
}
