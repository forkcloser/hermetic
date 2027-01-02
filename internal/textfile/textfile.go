// Package textfile reads a file somebody else wrote and hermetic reads whole: a
// manifest, a lock, a pointer file of git. Such a file is read before anyone
// said the project it is in may be trusted, so what it is and how long it is
// are not its author's to choose.
package textfile

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"sync"

	xos "go.farcloser.world/xos"
)

// Most is the length of the longest file [Read] reads, in bytes.
const Most = 16 << 20

var (
	// ErrNotFile is the error for a path that leads to something other than a
	// regular file.
	ErrNotFile = errors.New("not a regular file")
	// ErrTooLong is the error for a file longer than [Most].
	ErrTooLong = errors.New("file too long")
)

// Read returns the content of the regular file at path, or the one a symbolic
// link there leads to. Anything else is [ErrNotFile], and a file longer than
// [Most] is [ErrTooLong]. A path that leads nowhere is [io/fs.ErrNotExist].
func Read(path string) ([]byte, error) {
	// Before it is opened: a pipe is opened only once somebody writes to it,
	// and a device has no end to read to.
	info, err := os.Stat(path)
	if err != nil {
		return nil, err //nolint:wrapcheck // the system's own error names the path.
	}

	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%w: %s", ErrNotFile, path)
	}

	if info.Size() > Most {
		return nil, fmt.Errorf("%w: %s holds more than %d bytes", ErrTooLong, path, Most)
	}

	file, err := xos.Open(path) // #nosec G304 -- the path asked for, read within the bounds above.
	if err != nil {
		return nil, err //nolint:wrapcheck // the system's own error names the path.
	}

	defer file.Close() //nolint:errcheck // read only: nothing to lose at close.

	// What was measured is not what is read when the file changes in between.
	content, err := io.ReadAll(io.LimitReader(file, Most+1))
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", path, err)
	}

	if len(content) > Most {
		return nil, fmt.Errorf("%w: %s holds more than %d bytes", ErrTooLong, path, Most)
	}

	return content, nil
}

// Snapshot reads each file once: what the first read of a path gave, its
// content or its failure, is what every later read of that path gives.
//
// What is decided from several reads of a file is then decided from one state
// of it, and that state is the one a record of the decision can name: a file
// that changes while it is read twice would otherwise give a decision that no
// state of it explains. A nil Snapshot reads the file each time, as [Read].
type Snapshot struct {
	mutex sync.Mutex
	taken map[string]taken
}

// taken is what one read gave.
type taken struct {
	content []byte
	err     error
}

// Read is [Read] for the first read of path, and what that one gave for every
// other. The content is the caller's own to change.
func (s *Snapshot) Read(path string) ([]byte, error) {
	if s == nil {
		return Read(path)
	}

	s.mutex.Lock()
	defer s.mutex.Unlock()

	had, read := s.taken[path]
	if !read {
		had.content, had.err = Read(path)

		if s.taken == nil {
			s.taken = map[string]taken{}
		}

		s.taken[path] = had
	}

	return bytes.Clone(had.content), had.err
}
