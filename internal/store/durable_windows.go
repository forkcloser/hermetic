package store

import "os"

// A directory cannot be opened to be flushed.
const (
	flushesDirectories = false
	// Flushing needs a handle that may write, which a read-only file gives nobody.
	flushesReadOnly = false
)

// handOver writes a file through to the disk.
func handOver(file *os.File) error {
	return file.Sync() //nolint:wrapcheck // the caller names the file.
}
