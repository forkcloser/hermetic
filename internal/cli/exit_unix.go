//go:build unix

package cli

// exitStatus is the exit status an error carries, when it is that of a command
// that ran. Where a command takes the process's place, no error is one.
func exitStatus(error) (int, bool) {
	return 0, false
}
