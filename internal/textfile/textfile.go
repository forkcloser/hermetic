// Package textfile reads a file somebody else wrote and hermetic reads whole: a
// manifest, a lock, a pointer file of git. Such a file is read before anyone
// said the project it is in may be trusted, so what it is and how long it is
// are not its author's to choose.
package textfile

import (
	"errors"
	"fmt"
	"io"
	"os"

	xos "go.farcloser.world/xos"
)

// Most is the length of the longest file [Read] reads, in bytes.
//
// A manifest or a lock is decoded in a time that grows with the square of its
// keys and tables (https://github.com/corecloser/go-toml/issues/147), so its
// length is what bounds that time: a file of this length written to cost the
// most is decoded in seconds, and by that square one of sixteen megabytes in
// hours. The longest lock in use is a fifth of it, for fifteen tools on five
// platforms, and a project past it has includes to put its packages in.
const Most = 256 << 10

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
