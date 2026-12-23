package prepare

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf16"

	filesystem "go.farcloser.world/filesystem"
	xos "go.farcloser.world/xos"
)

// msysCookie is what the file of a link starts with, for the runtime of MSYS
// and of Cygwin.
const msysCookie = "!<symlink>"

// byteOrderMark is what such a link's target starts with.
const byteOrderMark = 0xFEFF

// beside makes, beside the launcher a name is on Windows, a file of the same
// name with no extension, which a program of the MSYS or Cygwin runtime reads
// as a link to the name's file and looks for before the launcher. The runtime
// rewrites the arguments of whatever it starts that is not one of its own, as
// the launcher is: two of its programs keep theirs only with nothing between
// them. The link is made for a name whose file the store holds, and removed
// for one it does not: one that leads nowhere would hide the launcher, which
// fetches the file.
func beside(dir, name, file string, held bool) error {
	// A name that ends as a program's file does would be written where another
	// name's launcher is.
	if strings.HasSuffix(strings.ToLower(name), exe()) {
		return nil
	}

	entry := filepath.Join(dir, binName, name)

	if !held {
		if err := os.Remove(entry); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("remove %s: %w", entry, err)
		}

		return nil
	}

	content := msysLink(file)

	// What a link holds does not make it one: a directory brought back by
	// what keeps no attribute (an archive, a cache) has the file, and no link.
	// #nosec G304 -- a file of a directory hermetic made.
	if had, err := xos.ReadFile(entry); err == nil && bytes.Equal(had, content) {
		return systemFile(entry)
	}

	return replace(dir, entry, func(aside string) error {
		if err := filesystem.WriteFile(aside, content, recordMode); err != nil {
			return err //nolint:wrapcheck // the caller names the name.
		}

		return systemFile(aside)
	})
}

// msysLink is the content of a link to a file: the cookie, then the file's
// path in UTF-16, little-endian, after a byte order mark and before a
// terminating zero. The path is the one Windows knows the file by: the runtime
// makes it its own.
func msysLink(file string) []byte {
	target := utf16.Encode([]rune(file))
	content := make([]byte, 0, len(msysCookie)+2*(len(target)+2))

	content = append(content, msysCookie...)
	content = binary.LittleEndian.AppendUint16(content, byteOrderMark)

	for _, unit := range target {
		content = binary.LittleEndian.AppendUint16(content, unit)
	}

	return binary.LittleEndian.AppendUint16(content, 0)
}
