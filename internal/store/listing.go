package store

import (
	"bytes"
	"fmt"
	"sort"
	"strconv"
	"strings"

	"github.com/forkcloser/hermetic/internal/digest"
)

// entry is one line of a tree's listing: a regular file or a symbolic link, at a
// path that uses "/".
type entry struct {
	path string
	// For a link: its target, as written.
	link   bool
	target string
	// For a file: whether it is executable, and the digest of its content.
	executable bool
	content    digest.Digest
}

const (
	fileKind       = "f"
	linkKind       = "l"
	executableFlag = "x"
	plainFlag      = "-"
)

// render is the listing of entries, in the form the package comment specifies.
func render(entries []entry) []byte {
	sorted := append([]entry(nil), entries...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].path < sorted[j].path })

	var listing bytes.Buffer

	for _, each := range sorted {
		if each.link {
			fmt.Fprintf(&listing, "%s\t%s\t%s\n", linkKind, strconv.Quote(each.target), strconv.Quote(each.path))

			continue
		}

		flag := plainFlag
		if each.executable {
			flag = executableFlag
		}

		fmt.Fprintf(&listing, "%s\t%s\t%s\t%s\n", fileKind, flag, each.content.Hex(), strconv.Quote(each.path))
	}

	return listing.Bytes()
}

// parse reads a listing back. It accepts only what [render] writes.
func parse(listing []byte) ([]entry, error) {
	var entries []entry

	for line := range strings.Lines(string(listing)) {
		parsed, err := parseLine(line)
		if err != nil {
			return nil, err
		}

		entries = append(entries, parsed)
	}

	if !bytes.Equal(render(entries), listing) {
		return nil, fmt.Errorf("%w: the listing is not in its canonical form", ErrCorrupt)
	}

	return entries, nil
}

func parseLine(line string) (entry, error) {
	malformed := fmt.Errorf("%w: listing line %q", ErrCorrupt, line)
	fields := strings.Split(strings.TrimSuffix(line, "\n"), "\t")

	switch {
	case len(fields) == 3 && fields[0] == linkKind:
		target, targetErr := strconv.Unquote(fields[1])
		path, pathErr := strconv.Unquote(fields[2])

		if targetErr != nil || pathErr != nil {
			return entry{}, malformed
		}

		return entry{path: path, link: true, target: target}, nil
	case len(fields) == 4 && fields[0] == fileKind:
		content, contentErr := digest.Parse(digest.Digest{}.Algorithm() + ":" + fields[2])
		path, pathErr := strconv.Unquote(fields[3])

		if contentErr != nil || pathErr != nil || (fields[1] != executableFlag && fields[1] != plainFlag) {
			return entry{}, malformed
		}

		return entry{path: path, executable: fields[1] == executableFlag, content: content}, nil
	default:
		return entry{}, malformed
	}
}
