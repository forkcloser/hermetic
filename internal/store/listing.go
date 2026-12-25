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
	var listing bytes.Buffer

	for _, each := range inOrder(entries) {
		if each.link {
			fmt.Fprintf(&listing, "%s\t%s\t%s\n", linkKind, strconv.Quote(each.target), strconv.Quote(each.path))

			continue
		}

		flag := plainFlag
		if each.executable {
			flag = executableFlag
		}

		fmt.Fprintf(&listing, "%s\t%s\t%s\t%s\n", fileKind, flag, each.content, strconv.Quote(each.path))
	}

	return listing.Bytes()
}

// inOrder is entries in the order a listing has them: by path.
func inOrder(entries []entry) []entry {
	sorted := append([]entry(nil), entries...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].path < sorted[j].path })

	return sorted
}

// differences says how the entries found on disk are not the listed ones: the
// first one that differs, in the order of the listing, and how many do. It
// words a refusal, and decides none.
func differences(listed, found []entry) (string, int) {
	listed, found = inOrder(listed), inOrder(found)

	var (
		first string
		count int
	)

	note := func(format string, said ...any) {
		if count == 0 {
			first = fmt.Sprintf(format, said...)
		}

		count++
	}

	wanted, seen := 0, 0

	for wanted < len(listed) && seen < len(found) {
		switch {
		case listed[wanted].path < found[seen].path:
			note("%q is missing", listed[wanted].path)

			wanted++
		case found[seen].path < listed[wanted].path:
			note("%q is not in the listing", found[seen].path)

			seen++
		default:
			if listed[wanted] != found[seen] {
				note("%s", changed(listed[wanted], found[seen]))
			}

			wanted, seen = wanted+1, seen+1
		}
	}

	// What is left of one has nothing of the other to stand against, and comes
	// after everything above in the order of the listing.
	for ; wanted < len(listed); wanted++ {
		note("%q is missing", listed[wanted].path)
	}

	for ; seen < len(found); seen++ {
		note("%q is not in the listing", found[seen].path)
	}

	return first, count
}

// changed says how the entry found at a path is not the one listed there.
func changed(listed, found entry) string {
	switch {
	case listed.link && found.link:
		return fmt.Sprintf("%q is a link to %q, and the listing says to %q", found.path, found.target, listed.target)
	case listed.link:
		return fmt.Sprintf("%q is a file, and the listing says a link to %q", found.path, listed.target)
	case found.link:
		return fmt.Sprintf("%q is a link to %q, and the listing says a file", found.path, found.target)
	case listed.content != found.content:
		return fmt.Sprintf("%q has the content %s, and the listing says %s", found.path, found.content, listed.content)
	case found.executable:
		return fmt.Sprintf("%q is executable, and the listing says it is not", found.path)
	default:
		return fmt.Sprintf("%q is not executable, and the listing says it is", found.path)
	}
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
		content, contentErr := digest.Parse(fields[2])
		path, pathErr := strconv.Unquote(fields[3])

		if contentErr != nil || pathErr != nil || (fields[1] != executableFlag && fields[1] != plainFlag) {
			return entry{}, malformed
		}

		return entry{path: path, executable: fields[1] == executableFlag, content: content}, nil
	default:
		return entry{}, malformed
	}
}
