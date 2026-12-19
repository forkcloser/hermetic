//go:build !darwin && !windows

package store

import "os"

const (
	flushesDirectories = true
	flushesReadOnly    = true
)

// handOver writes a file through to the disk.
func handOver(file *os.File) error {
	return file.Sync() //nolint:wrapcheck // the caller names the file.
}
