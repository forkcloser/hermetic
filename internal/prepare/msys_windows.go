//go:build windows

package prepare

import (
	"fmt"
	"syscall"
)

// systemFile gives a file the attribute by which the runtime of MSYS and of
// Cygwin knows one that may be a link: without it the file is read as what it
// holds. A file that has it is left as it is.
func systemFile(path string) error {
	name, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return fmt.Errorf("mark %s: %w", path, err)
	}

	if had, err := syscall.GetFileAttributes(name); err == nil && had&syscall.FILE_ATTRIBUTE_SYSTEM != 0 {
		return nil
	}

	if err := syscall.SetFileAttributes(name, syscall.FILE_ATTRIBUTE_SYSTEM); err != nil {
		return fmt.Errorf("mark %s: %w", path, err)
	}

	return nil
}
