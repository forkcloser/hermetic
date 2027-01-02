package store

import (
	"archive/tar"
	"archive/zip"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/forkcloser/go-compress/bzip2"
	"github.com/forkcloser/go-compress/gzip"
	"github.com/forkcloser/go-compress/xz"
	"github.com/forkcloser/go-compress/zstd"
)

// Format is how a blob becomes a tree.
type Format string

const (
	// FormatTarGz is a gzip-compressed tar archive.
	FormatTarGz Format = "tar.gz"
	// FormatTarXz is an xz-compressed tar archive.
	FormatTarXz Format = "tar.xz"
	// FormatTarBz2 is a bzip2-compressed tar archive.
	FormatTarBz2 Format = "tar.bz2"
	// FormatTarZst is a zstd-compressed tar archive.
	FormatTarZst Format = "tar.zst"
	// FormatZip is a zip archive.
	FormatZip Format = "zip"
	// FormatNone is a blob that is itself the one file of its tree, an
	// executable.
	FormatNone Format = "none"
)

// Known reports whether the store can unpack the format.
func (f Format) Known() bool {
	switch f {
	case FormatTarGz, FormatTarXz, FormatTarBz2, FormatTarZst, FormatZip, FormatNone:
		return true
	default:
		return false
	}
}

// entry is what unpacking wrote at a path, which uses "/": a regular file or a
// symbolic link.
type entry struct {
	path string
	// For a link: its target, as written.
	link   bool
	target string
	// For a file: whether the archive marks it executable.
	executable bool
}

// terms is what an archive is held to as it is unpacked: how much it may hold,
// and the links, by path, it may point out of the tree with.
type terms struct {
	limits  Limits
	outside map[string]bool
}

// unpack writes what a blob holds under into, and returns the entries it wrote.
// file names the one file of a [FormatNone] tree.
func unpack(format Format, blob *os.File, into *os.Root, file string, under terms) ([]entry, error) {
	entries, err := unpacked(format, blob, into, file, under)
	if err != nil {
		return nil, err
	}

	if err = distinct(into, entries); err != nil {
		return nil, err
	}

	return entries, confined(into, entries, under.outside)
}

// distinct fails when the disk took two names of the archive for one: a
// directory written as "Tool" and as "tool" is one directory where case is
// folded, and the tree there is not the one the archive describes. Such an
// archive is whole only where its names are apart, and is refused elsewhere
// by saying so.
func distinct(into *os.Root, entries []entry) error {
	listed := map[string]map[string]bool{}

	for _, each := range entries {
		if err := apart(into, each.path, listed); err != nil {
			return err
		}
	}

	return nil
}

// apart fails when a directory on the way to name, or name itself, is on the
// disk under another spelling. listed keeps what each directory was read to
// hold, by the spelling it was asked under.
func apart(into *os.Root, name string, listed map[string]map[string]bool) error {
	parent := "."

	for part := range strings.SplitSeq(name, "/") {
		names, read := listed[parent]
		if !read {
			names = map[string]bool{}

			found, err := fs.ReadDir(into.FS(), parent)
			if err != nil {
				return fmt.Errorf("read the tree: %w", err)
			}

			for _, each := range found {
				names[each.Name()] = true
			}

			listed[parent] = names
		}

		if !names[part] {
			return fmt.Errorf("%w: this file system takes %+q and %s for one name, and cannot hold the archive: "+
				"it unpacks where the two are apart",
				ErrUnsupported, path.Join(parent, part), spelled(into, parent, part, names))
		}

		parent = path.Join(parent, part)
	}

	return nil
}

// spelled is the name, among those a directory holds, that the disk takes for
// part, quoted; or what to say when none is found to be. A hard link is the
// same file under a name the disk does tell apart: of the names that are the
// file, the one that differs by case alone is it, and failing that the only one.
// Quoted in ASCII: two Unicode forms of a name print alike otherwise.
func spelled(into *os.Root, parent, part string, names map[string]bool) string {
	asked, err := into.Lstat(filepath.FromSlash(path.Join(parent, part)))
	if err != nil {
		return "another it holds"
	}

	var same []string

	for held := range names {
		info, err := into.Lstat(filepath.FromSlash(path.Join(parent, held)))
		if err != nil || !os.SameFile(asked, info) {
			continue
		}

		if strings.EqualFold(held, part) {
			return fmt.Sprintf("%+q", path.Join(parent, held))
		}

		same = append(same, held)
	}

	if len(same) == 1 {
		return fmt.Sprintf("%+q", path.Join(parent, same[0]))
	}

	return "another it holds"
}

// twice is the error for a name the disk already holds as it is written: the
// archive's own second entry of that name, or another of its names the disk
// takes for the same.
func twice(into *os.Root, name string) error {
	if err := apart(into, name, map[string]map[string]bool{}); err != nil {
		return err
	}

	return fmt.Errorf("%w: %q appears twice", ErrUnsupported, name)
}

// mostLinks is how many links one link is followed through before it is taken
// for one that leads nowhere.
const mostLinks = 40

// longestTarget is the length of the longest target a symbolic link is unpacked
// with, in bytes: no system resolves a longer path.
const longestTarget = 4096

// confined fails when a link leads out of the tree once every link on its way
// is followed. Each is checked alone as it is written, as its target reads;
// two that each read as inside lead out together ("d/b" to "..", then "c" to
// "d/b/.."), and only the whole tree says so. A link accepted as it is, is not
// looked at, and one that leads through it is one that leads out.
//
// The names say it for every host; the disk says it for this one, where two
// names an archive writes apart may be one (case, a Unicode form): each link
// is followed there too, and may lead nowhere, never out. Not with
// [os.Root.Stat]: on Windows it panics on a link to ".".
func confined(into *os.Root, entries []entry, outside map[string]bool) error {
	tree, err := filepath.EvalSymlinks(into.Name())
	if err != nil {
		return fmt.Errorf("find the tree being unpacked: %w", err)
	}

	links := map[string]string{}

	for _, each := range entries {
		if each.link {
			links[each.path] = each.target
		}
	}

	for _, each := range entries {
		if !each.link || outside[each.path] {
			continue
		}

		if leaves(links, each.path) || strays(tree, each.path) {
			return fmt.Errorf("%w: the link %q, to %q, leads outside the tree through the links on its way",
				ErrUnsafe, each.path, each.target)
		}
	}

	return nil
}

// strays reports whether a link of the tree at the directory tree, a physical
// path, leads out of it on the disk. It is followed a name at a time, and is
// out as soon as it stands outside, whatever follows: a name that is not
// there yet, past that point, is one somebody can make. Inside the tree, a
// name that is not there leads nowhere.
func strays(tree, link string) bool {
	var (
		stands  = tree
		pending = strings.Split(link, "/")
		crossed = 0
	)

	for len(pending) > 0 {
		part := pending[0]
		pending = pending[1:]

		switch part {
		case "", ".":
			continue
		case "..":
			if stands == tree {
				return true
			}

			stands = filepath.Dir(stands)

			continue
		}

		next := filepath.Join(stands, part)

		info, err := os.Lstat(next)

		switch {
		case err != nil:
			return !errors.Is(err, fs.ErrNotExist)
		case info.IsDir():
			stands = next

			continue
		case info.Mode()&fs.ModeSymlink == 0:
			return false
		}

		target, err := os.Readlink(next)

		crossed++
		if err != nil || crossed > mostLinks || rooted(target) {
			return true
		}

		pending = append(strings.Split(filepath.ToSlash(target), "/"), pending...)
	}

	return false
}

// rooted reports whether a link's target, as the disk gives it back, starts
// anywhere but at the link: Windows has targets that are not absolute and
// still name a drive, or the root of the current one.
func rooted(target string) bool {
	return filepath.IsAbs(target) || filepath.VolumeName(target) != "" || path.IsAbs(filepath.ToSlash(target))
}

// leaves reports whether the path start, a link of the tree, leads out of the
// tree, or through more links than one is followed through.
func leaves(links map[string]string, start string) bool {
	var (
		reached []string
		pending = strings.Split(start, "/")
		crossed = 0
	)

	for len(pending) > 0 {
		part := pending[0]
		pending = pending[1:]

		switch part {
		case "", ".":
			continue
		case "..":
			if len(reached) == 0 {
				return true
			}

			reached = reached[:len(reached)-1]

			continue
		}

		target, link := links[strings.Join(append(slices.Clip(reached), part), "/")]
		if !link {
			reached = append(reached, part)

			continue
		}

		crossed++
		if crossed > mostLinks || path.IsAbs(target) {
			return true
		}

		pending = append(strings.Split(target, "/"), pending...)
	}

	return false
}

func unpacked(format Format, blob *os.File, into *os.Root, file string, under terms) ([]entry, error) {
	switch format {
	case FormatTarGz, FormatTarXz, FormatTarBz2, FormatTarZst:
		uncompressed, err := decompress(format, blob)
		if err != nil {
			return nil, err
		}

		defer uncompressed.Close() //nolint:errcheck // read only: nothing to lose at close.

		return unpackTar(uncompressed, into, under)
	case FormatZip:
		return unpackZip(blob, into, under)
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

// decompress reads a compressed tar archive's bytes as the tar they hold.
func decompress(format Format, blob io.Reader) (io.ReadCloser, error) {
	var (
		uncompressed io.ReadCloser
		err          = errors.ErrUnsupported
	)

	switch format {
	case FormatTarGz:
		uncompressed, err = gzip.NewReader(blob)
	case FormatTarXz:
		uncompressed, err = xz.NewReader(blob)
	case FormatTarZst:
		uncompressed, err = zstd.NewReader(blob)
	case FormatTarBz2:
		uncompressed, err = bzip2.NewReader(blob)
	case FormatZip, FormatNone:
		// Not a compressed tar.
	}

	if err != nil {
		return nil, fmt.Errorf("%w: not %s: %w", ErrUnsupported, format, err)
	}

	return uncompressed, nil
}

func unpackTar(uncompressed io.Reader, into *os.Root, under terms) ([]entry, error) {
	var (
		entries []entry
		files   = map[string]entry{}
		limits  = under.limits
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

		written, err := unpackTarEntry(header, archive, into, files, under.outside)
		if err != nil {
			return nil, err
		}

		if written != nil {
			entries = append(entries, *written)

			if !written.link {
				files[written.path] = *written
			}
		}
	}
}

// unpackZip writes what a zip archive holds. The sizes its directory declares
// are the archive's own word: what is counted is what is read.
func unpackZip(blob *os.File, into *os.Root, under terms) ([]entry, error) {
	limits := under.limits

	info, err := blob.Stat()
	if err != nil {
		return nil, fmt.Errorf("read the blob: %w", err)
	}

	archive, err := zip.NewReader(blob, info.Size())
	if err != nil {
		return nil, fmt.Errorf("%w: not zip: %w", ErrUnsupported, err)
	}

	if len(archive.File) > limits.TreeEntries {
		return nil, fmt.Errorf("%w: it holds more than %d entries", ErrTooLarge, limits.TreeEntries)
	}

	var (
		entries []entry
		left    = limits.TreeBytes
	)

	for _, each := range archive.File {
		written, read, err := unpackZipEntry(each, into, left, limits.TreeBytes, under.outside)
		if err != nil {
			return nil, err
		}

		left -= read

		if written != nil {
			entries = append(entries, *written)
		}
	}

	return entries, nil
}

// unpackZipEntry writes one entry of a zip archive, reading at most left bytes of
// it, and returns what it wrote, or nil for a directory, and how many bytes it
// read. limit is the archive's whole allowance, for the error, and
// outside the links that may point out of the tree.
func unpackZipEntry(
	each *zip.File,
	into *os.Root,
	left, limit int64,
	outside map[string]bool,
) (*entry, int64, error) {
	name, err := local(each.Name)
	if err != nil {
		return nil, 0, err
	}

	mode := each.Mode()

	if mode.IsDir() {
		return nil, 0, makeDirectories(into, name)
	}

	if !mode.IsRegular() && mode.Type() != fs.ModeSymlink {
		return nil, 0, fmt.Errorf("%w: %q is neither a file, a directory nor a symbolic link (mode %v)",
			ErrUnsupported, each.Name, mode)
	}

	content, err := each.Open()
	if err != nil {
		return nil, 0, fmt.Errorf("%w: not zip: %q: %w", ErrUnsupported, each.Name, err)
	}

	defer content.Close() //nolint:errcheck // read only: nothing to lose at close.

	from := &member{content: content}
	counted := &bounded{source: from, limit: limit, left: left}

	var written entry

	if mode.IsRegular() {
		written, err = writeFile(into, name, counted, mode.Perm()&executableBits != 0)
	} else {
		// A link's content is its target, held in memory: read as far as the
		// archive says it goes, it would be as much memory as a tree may be
		// bytes.
		var target []byte

		target, err = io.ReadAll(io.LimitReader(counted, longestTarget+1))

		switch {
		case err != nil:
		case len(target) > longestTarget:
			err = fmt.Errorf("%w: the link %q has a target longer than %d bytes", ErrUnsupported, each.Name,
				longestTarget)
		default:
			written, err = writeLink(into, name, string(target), outside[name])
		}
	}

	if err != nil {
		return nil, 0, from.refused(each.Name, err)
	}

	return &written, left - counted.left, nil
}

// unpackTarEntry writes one entry of a tar archive, and returns what it wrote, or
// nil for an entry that writes nothing. files holds the files the archive
// wrote before this entry, by path, and outside the links that may point out of
// the tree.
func unpackTarEntry(
	header *tar.Header,
	content io.Reader,
	into *os.Root,
	files map[string]entry,
	outside map[string]bool,
) (*entry, error) {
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
		from := &member{content: content}

		written, err := writeFile(into, name, from, header.FileInfo().Mode().Perm()&executableBits != 0)
		if err != nil {
			return nil, from.refused(header.Name, err)
		}

		return &written, nil
	case tar.TypeSymlink:
		written, err := writeLink(into, name, header.Linkname, outside[name])
		if err != nil {
			return nil, err
		}

		return &written, nil
	case tar.TypeLink:
		written, err := writeSame(into, name, header.Linkname, files)
		if err != nil {
			return nil, err
		}

		return &written, nil
	default:
		return nil, fmt.Errorf("%w: %q is neither a file, a directory nor a link (tar type %q)",
			ErrUnsupported, header.Name, header.Typeflag)
	}
}

// member is the content of one entry as its archive gives it. What it fails
// with is the archive's doing; whatever else fails while the entry is written
// is the disk's.
type member struct {
	content io.Reader
	failed  error
}

func (m *member) Read(into []byte) (int, error) {
	read, err := m.content.Read(into)
	// io.EOF itself is the end, as a copy takes it: an error that wraps it
	// is a failure there, and is one here.
	if err != nil && err != io.EOF {
		m.failed = err
	}

	return read, err //nolint:wrapcheck // the content's own error, io.EOF included.
}

// refused is what writing the entry failed with: [ErrUnsupported] when its
// content did not read, which an archive cut inside a file gives, or one whose
// stream does not decompress there, and the failure as it is otherwise.
// Content past the limit is [ErrTooLarge] already.
func (m *member) refused(name string, err error) error {
	if m.failed == nil || errors.Is(m.failed, ErrTooLarge) {
		return err
	}

	return fmt.Errorf("%w: %q does not read: %w", ErrUnsupported, name, m.failed)
}

// local is the canonical form of an archive entry's name, a path under the tree
// that uses "/"; a name that is not one is [ErrUnsafe]. A backslash is refused: it
// is a separator on one host and a character on another, and a tree is the same on
// every host. So is a name that is not UTF-8, as [ErrUnsupported]: one disk
// takes its bytes and another refuses them.
func local(name string) (string, error) {
	cleaned := strings.TrimSuffix(strings.TrimPrefix(name, "./"), "/")

	switch {
	case cleaned == "" || cleaned == ".":
		return "", fmt.Errorf("%w: %q names the tree itself", ErrUnsafe, name)
	case strings.Contains(cleaned, `\`):
		return "", fmt.Errorf("%w: %q holds a backslash", ErrUnsafe, name)
	case path.Clean(cleaned) != cleaned || !filepath.IsLocal(filepath.FromSlash(cleaned)):
		return "", fmt.Errorf("%w: %q is not a path under the tree", ErrUnsafe, name)
	case !utf8.ValidString(cleaned):
		// After what is unsafe: a name that leaves the tree is that first,
		// whatever its bytes.
		return "", fmt.Errorf("%w: the name %q is not UTF-8", ErrUnsupported, name)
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
			if err := apart(into, reached, map[string]map[string]bool{}); err != nil {
				return err
			}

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
		return entry{}, twice(into, name)
	}

	if err != nil {
		return entry{}, fmt.Errorf("unpack %q: %w", name, err)
	}

	defer file.Close() //nolint:errcheck // closed and checked below on the path that succeeds.

	if _, err := io.Copy(file, content); err != nil {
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

	return entry{path: name, executable: executable}, nil
}

// writeSame writes at name, which must not exist yet, the file a tar archive's
// hard link names: a second name for a file the archive wrote before it. The tree
// lists it as a file of its own with that file's content. The file is found among
// those this unpack wrote, never on the disk: a name the disk would resolve through
// a symbolic link is the file of another path, or of another tree.
func writeSame(into *os.Root, name, target string, files map[string]entry) (entry, error) {
	named, err := local(target)
	if err != nil {
		return entry{}, err
	}

	same, found := files[named]
	if !found {
		return entry{}, fmt.Errorf("%w: %q is a hard link to %q, which is not a file the archive holds before it",
			ErrUnsupported, name, target)
	}

	if err = makeParents(into, name); err != nil {
		return entry{}, err
	}

	err = into.Link(filepath.FromSlash(named), filepath.FromSlash(name))
	if errors.Is(err, fs.ErrExist) {
		return entry{}, twice(into, name)
	}

	if err != nil {
		return entry{}, fmt.Errorf("unpack %q: %w", name, err)
	}

	return entry{path: name, executable: same.executable}, nil
}

// writeLink writes a symbolic link at name, which must not exist yet. Its target is
// kept as written, and must not lead out of the tree as it reads: absolute, or with
// more ".." than the link is deep, unless the link is one accepted as it is. A
// target that reads as inside can still leave through another link: [confined]
// says so once the whole tree is written.
func writeLink(into *os.Root, name, target string, accepted bool) (entry, error) {
	leaves := path.IsAbs(target) || !filepath.IsLocal(filepath.FromSlash(path.Join(path.Dir(name), target)))

	if target == "" || strings.Contains(target, `\`) || (leaves && !accepted) {
		return entry{}, fmt.Errorf("%w: the link %q points to %q, outside the tree", ErrUnsafe, name, target)
	}

	if err := makeParents(into, name); err != nil {
		return entry{}, err
	}

	err := into.Symlink(target, filepath.FromSlash(name))
	if errors.Is(err, fs.ErrExist) {
		return entry{}, twice(into, name)
	}

	if err != nil {
		return entry{}, fmt.Errorf("unpack %q: %w", name, err)
	}

	return entry{path: name, link: true, target: target}, nil
}
