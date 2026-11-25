package store

import (
	"archive/tar"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/forkcloser/hermetic/internal/digest"
)

// Format is how a blob becomes a tree.
type Format string

const (
	// FormatTarGz is a gzip-compressed tar archive.
	FormatTarGz Format = "tar.gz"
	// FormatNone is a blob that is itself the one file of its tree, an
	// executable.
	FormatNone Format = "none"
)

// Known reports whether the store can unpack the format.
func (f Format) Known() bool {
	return f == FormatTarGz || f == FormatNone
}

// unpack writes what a blob holds under into, and returns the entries it wrote.
// file names the one file of a [FormatNone] tree.
func unpack(format Format, blob io.Reader, into *os.Root, file string, limits Limits) ([]entry, error) {
	switch format {
	case FormatTarGz:
		return unpackTarGz(blob, into, limits)
	case FormatNone:
		name, err := local(file)
		if err != nil {
			return nil, err
		}

		written, err := writeFile(into, name, blob, true)
		if err != nil {
			return nil, err
		}

		return []entry{written}, nil
	default:
		return nil, fmt.Errorf("%w: format %q", ErrUnsupported, format)
	}
}

func unpackTarGz(blob io.Reader, into *os.Root, limits Limits) ([]entry, error) {
	uncompressed, err := gzip.NewReader(blob)
	if err != nil {
		return nil, fmt.Errorf("%w: not gzip: %w", ErrUnsupported, err)
	}

	var (
		entries []entry
		archive = tar.NewReader(bound(uncompressed, limits.TreeBytes))
	)

	for seen := 1; ; seen++ {
		header, err := archive.Next()

		switch {
		case errors.Is(err, io.EOF):
			return entries, nil
		case errors.Is(err, ErrTooLarge):
			return nil, err //nolint:wrapcheck // the limit's own error, passed through the tar reader.
		case err != nil:
			return nil, fmt.Errorf("%w: not tar: %w", ErrUnsupported, err)
		case seen > limits.TreeEntries:
			return nil, fmt.Errorf("%w: it holds more than %d entries", ErrTooLarge, limits.TreeEntries)
		}

		written, err := unpackTarEntry(header, archive, into)
		if err != nil {
			return nil, err
		}

		if written != nil {
			entries = append(entries, *written)
		}
	}
}

// unpackTarEntry writes one entry of a tar archive, and returns its line of the
// listing, or nil for an entry that has none.
func unpackTarEntry(header *tar.Header, content io.Reader, into *os.Root) (*entry, error) {
	if header.Typeflag == tar.TypeXGlobalHeader {
		return nil, nil //nolint:nilnil // an entry with no line and no error: metadata for the archive as a whole.
	}

	// The archive's own top directory, as tar writes it for "-C dir .": the tree.
	if header.Typeflag == tar.TypeDir && (header.Name == "./" || header.Name == ".") {
		return nil, nil //nolint:nilnil // an entry with no line and no error: the tree exists already.
	}

	name, err := local(header.Name)
	if err != nil {
		return nil, err
	}

	switch header.Typeflag {
	case tar.TypeDir:
		return nil, makeDirectories(into, name)
	case tar.TypeReg:
		written, err := writeFile(into, name, content, header.FileInfo().Mode().Perm()&executableBits != 0)
		if err != nil {
			return nil, err
		}

		return &written, nil
	case tar.TypeSymlink:
		written, err := writeLink(into, name, header.Linkname)
		if err != nil {
			return nil, err
		}

		return &written, nil
	default:
		return nil, fmt.Errorf("%w: %q is neither a file, a directory nor a symbolic link (tar type %q)",
			ErrUnsupported, header.Name, header.Typeflag)
	}
}

// local is the canonical form of an archive entry's name, a path under the tree
// that uses "/"; a name that is not one is [ErrUnsafe]. A backslash is refused: it
// is a separator on one host and a character on another, and a tree is the same on
// every host.
func local(name string) (string, error) {
	cleaned := strings.TrimSuffix(strings.TrimPrefix(name, "./"), "/")

	switch {
	case cleaned == "" || cleaned == ".":
		return "", fmt.Errorf("%w: %q names the tree itself", ErrUnsafe, name)
	case strings.Contains(cleaned, `\`):
		return "", fmt.Errorf("%w: %q holds a backslash", ErrUnsafe, name)
	case path.Clean(cleaned) != cleaned || !filepath.IsLocal(filepath.FromSlash(cleaned)):
		return "", fmt.Errorf("%w: %q is not a path under the tree", ErrUnsafe, name)
	default:
		return cleaned, nil
	}
}

// makeDirectories creates the directory at name and those above it. None of them
// may exist as anything but a directory: writing through a symbolic link would put
// an entry somewhere other than where its path says.
func makeDirectories(into *os.Root, name string) error {
	reached := ""

	for part := range strings.SplitSeq(name, "/") {
		reached = path.Join(reached, part)

		info, err := into.Lstat(filepath.FromSlash(reached))

		switch {
		case errors.Is(err, fs.ErrNotExist):
			if made := into.Mkdir(filepath.FromSlash(reached), directoryMode); made != nil {
				return fmt.Errorf("unpack %q: %w", name, made)
			}
		case err != nil:
			return fmt.Errorf("unpack %q: %w", name, err)
		case !info.IsDir():
			return fmt.Errorf("%w: %q is under %q, which is not a directory", ErrUnsafe, name, reached)
		}
	}

	return nil
}

// makeParents creates the directories above name.
func makeParents(into *os.Root, name string) error {
	if parent := path.Dir(name); parent != "." {
		return makeDirectories(into, parent)
	}

	return nil
}

// writeFile writes a regular file at name, which must not exist yet.
func writeFile(into *os.Root, name string, content io.Reader, executable bool) (entry, error) {
	if err := makeParents(into, name); err != nil {
		return entry{}, err
	}

	file, err := into.OpenFile(filepath.FromSlash(name), os.O_WRONLY|os.O_CREATE|os.O_EXCL, writingFileMode)
	if errors.Is(err, fs.ErrExist) {
		return entry{}, fmt.Errorf("%w: %q appears twice", ErrUnsupported, name)
	}

	if err != nil {
		return entry{}, fmt.Errorf("unpack %q: %w", name, err)
	}

	defer file.Close() //nolint:errcheck // closed and checked below on the path that succeeds.

	hashed := digest.NewHash()

	if _, err := io.Copy(io.MultiWriter(file, hashed), content); err != nil {
		return entry{}, fmt.Errorf("unpack %q: %w", name, err)
	}

	mode := fs.FileMode(sealedFileMode)
	if executable {
		mode = sealedExecutableMode
	}

	if err := file.Chmod(mode); err != nil {
		return entry{}, fmt.Errorf("unpack %q: %w", name, err)
	}

	if err := handOver(file); err != nil {
		return entry{}, fmt.Errorf("unpack %q: %w", name, err)
	}

	if err := file.Close(); err != nil {
		return entry{}, fmt.Errorf("unpack %q: %w", name, err)
	}

	return entry{path: name, executable: executable, content: hashed.Digest()}, nil
}

// writeLink writes a symbolic link at name, which must not exist yet. Its target is
// kept as written, and must not lead out of the tree as it reads: absolute, or with
// more ".." than the link is deep. The store never follows a link; whoever does
// must stay under the tree by other means, since a target that reads as inside can
// still leave through another link.
func writeLink(into *os.Root, name, target string) (entry, error) {
	if target == "" || path.IsAbs(target) || strings.Contains(target, `\`) ||
		!filepath.IsLocal(filepath.FromSlash(path.Join(path.Dir(name), target))) {
		return entry{}, fmt.Errorf("%w: the link %q points to %q, outside the tree", ErrUnsafe, name, target)
	}

	if err := makeParents(into, name); err != nil {
		return entry{}, err
	}

	err := into.Symlink(target, filepath.FromSlash(name))
	if errors.Is(err, fs.ErrExist) {
		return entry{}, fmt.Errorf("%w: %q appears twice", ErrUnsupported, name)
	}

	if err != nil {
		return entry{}, fmt.Errorf("unpack %q: %w", name, err)
	}

	return entry{path: name, link: true, target: target}, nil
}
