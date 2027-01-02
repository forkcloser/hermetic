package store

import (
	"fmt"
	"io"
)

// What [Limits] holds an archive to when a field is zero.
const (
	DefaultTreeBytes   int64 = 32 << 30
	DefaultTreeEntries       = 1 << 21
)

// Limits bounds what one package may cost: it is content from elsewhere, a file
// can be served without end, and a small archive can be made to unpack without
// end. Past a limit, storing the file or unpacking it is [ErrTooLarge]. A zero
// field is its default.
type Limits struct {
	// TreeBytes is how many bytes an archive may decompress to, its own headers
	// included, and how long a file may be, announced or not.
	TreeBytes int64
	// TreeEntries is how many entries an archive may hold, of every kind.
	TreeEntries int
}

func (l Limits) orDefaults() Limits {
	if l.TreeBytes == 0 {
		l.TreeBytes = DefaultTreeBytes
	}

	if l.TreeEntries == 0 {
		l.TreeEntries = DefaultTreeEntries
	}

	return l
}

// bounded reads from a source up to a limit, and fails with [ErrTooLarge] when
// the source holds more.
type bounded struct {
	source io.Reader
	limit  int64
	left   int64
}

func bound(source io.Reader, limit int64) *bounded {
	return &bounded{source: source, limit: limit, left: limit}
}

func (b *bounded) Read(into []byte) (int, error) {
	if b.left == 0 {
		// At the limit: the source may end here, and only more is too much.
		var one [1]byte

		if read, err := b.source.Read(one[:]); read == 0 {
			return 0, err //nolint:wrapcheck // the source's own error, io.EOF included.
		}

		return 0, fmt.Errorf("%w: it decompresses to more than %d bytes", ErrTooLarge, b.limit)
	}

	if int64(len(into)) > b.left {
		into = into[:b.left]
	}

	read, err := b.source.Read(into)
	b.left -= int64(read)

	return read, err //nolint:wrapcheck // the source's own error, io.EOF included.
}
