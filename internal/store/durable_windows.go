package store

import "os"

// A directory cannot be opened to be flushed.
const flushesDirectories = false

// handOver writes a file through to the disk.
func handOver(file *os.File) error {
	return file.Sync() //nolint:wrapcheck // the caller names the file.
}
