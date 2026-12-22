package store

import (
	"errors"
	"os"
	"syscall"
)

const (
	flushesDirectories = true
	flushesReadOnly    = true
)

// handOver writes a file through to the disk, which may still hold it in its own
// cache: [settle] empties that. (*os.File).Sync does both at once here, at a few
// milliseconds a file.
func handOver(file *os.File) error {
	for {
		err := syscall.Fsync(int(file.Fd()))
		if !errors.Is(err, syscall.EINTR) {
			return err //nolint:wrapcheck // the caller names the file.
		}
	}
}
