package store

import (
	"context"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"

	xos "go.farcloser.world/xos"

	"github.com/forkcloser/hermetic/internal/digest"
	"github.com/forkcloser/hermetic/internal/machine"
)

// Inside a tree's entry: what was unpacked, and beside it the files the archive
// marks executable. A volume of Windows keeps no such mark, and a tree made
// there for another system is still asked what it runs.
const (
	contentName     = "tree"
	executablesName = "executables"
	// windows is the operating system whose archives mark no file executable.
	windows = "windows"
)

// Key is the name of the tree that unpacking a blob gives: the digest of all
// that decides what unpacking writes. file names the one file of a
// [FormatNone] tree, and counts for no other; outside is the links kept as
// they are, in any order.
func Key(blob digest.Digest, format Format, file string, outside ...string) digest.Digest {
	lines := []string{
		"blob\t" + blob.String() + "\n",
		"format\t" + string(format) + "\n",
	}

	if format == FormatNone {
		lines = append(lines, "file\t"+strconv.Quote(file)+"\n")
	}

	for _, link := range slices.Compact(slices.Sorted(slices.Values(outside))) {
		lines = append(lines, "outside\t"+strconv.Quote(link)+"\n")
	}

	return digest.Of([]byte(strings.Join(lines, "")))
}

// Tree returns the directory of the tree with a name, see [Key], and whether
// the store holds it. A tree the store holds is one it unpacked: it is not
// read, and not checked.
func (s *Store) Tree(name digest.Digest) (string, bool, error) {
	path, held, err := s.held(trees, name)
	if err != nil || !held {
		return "", false, err
	}

	return filepath.Join(path, contentName), true, nil
}

// Where returns the path a file of a tree has in this store, whether the store
// holds the tree or not: the one [Store.Executable] returns once it does. It
// reads nothing, and vouches for nothing.
func (s *Store) Where(name digest.Digest, file string) (string, error) {
	local := filepath.FromSlash(file)

	if name.IsZero() || !filepath.IsLocal(local) {
		return "", fmt.Errorf("%q in the tree %s: %w", file, name, fs.ErrInvalid)
	}

	return filepath.Join(s.entry(trees, name), contentName, local), nil
}

// Executable returns the path of an executable file of a tree the store holds,
// named by its path in the tree. The path is followed through the tree's links,
// and never out of the tree: a file reached outside it would be one the store
// did not unpack.
func (s *Store) Executable(name digest.Digest, file string) (string, error) {
	return s.Runnable(name, file, runtime.GOOS)
}

// Runnable is [Store.Executable] for a tree made for the operating system
// system, as Go names it, whatever this one is. What runs on Windows is marked
// by nothing an archive records, and an archive made there marks no file
// executable: a file of a Windows tree is runnable when it is a regular file.
func (s *Store) Runnable(name digest.Digest, file, system string) (string, error) {
	tree, held, err := s.Tree(name)
	if err != nil {
		return "", err
	}

	if !held {
		return "", fmt.Errorf("the tree %s: %w", name, fs.ErrNotExist)
	}

	under, err := xos.OpenRoot(tree)
	if err != nil {
		return "", fmt.Errorf("open the tree %s: %w", name, err)
	}

	defer under.Close() //nolint:errcheck // a directory handle: nothing to lose at close.

	info, err := under.Stat(filepath.FromSlash(file))
	if err != nil {
		return "", fmt.Errorf("%q in the tree %s: %w", file, name, err)
	}

	if !info.Mode().IsRegular() || (system != windows && runtime.GOOS != windows &&
		info.Mode().Perm()&executableBits == 0) {
		return "", fmt.Errorf("%w: %q in the tree %s is not an executable file", ErrUnsupported, file, name)
	}

	return filepath.Join(tree, filepath.FromSlash(file)), nil
}

// Built reads what a file of a tree the store holds was built for, and whether
// it is a program of a system at all: see [machine.Read]. The path is followed
// as [Store.Executable] follows it, and never out of the tree.
func (s *Store) Built(name digest.Digest, file string) (machine.Built, bool, error) {
	tree, held, err := s.Tree(name)
	if err != nil {
		return machine.Built{}, false, err
	}

	if !held {
		return machine.Built{}, false, fmt.Errorf("the tree %s: %w", name, fs.ErrNotExist)
	}

	under, err := xos.OpenRoot(tree)
	if err != nil {
		return machine.Built{}, false, fmt.Errorf("open the tree %s: %w", name, err)
	}

	defer under.Close() //nolint:errcheck // a directory handle: nothing to lose at close.

	program, err := under.Open(filepath.FromSlash(file))
	if err != nil {
		return machine.Built{}, false, fmt.Errorf("%q in the tree %s: %w", file, name, err)
	}

	defer program.Close() //nolint:errcheck // read only: nothing to lose at close.

	built, native, err := machine.Read(program)
	if err != nil {
		return machine.Built{}, false, fmt.Errorf("%q in the tree %s: %w", file, name, err)
	}

	return built, native, nil
}

// Unpack makes a tree of a blob the store holds, and returns the tree's name:
// [Key]'s, of the same arguments. The blob is read whole first, and held to its
// name: one that is not what its name says is removed, and is [ErrCorrupt].
// file names the one file of a [FormatNone] tree, and is ignored otherwise. An
// archive that cannot be a tree is [ErrUnsupported], [ErrUnsafe] or
// [ErrTooLarge], and leaves nothing in the store.
//
// outside names the symbolic links of the archive, by their path, that are kept
// though their target leads out of the tree; any other such link is [ErrUnsafe].
func (s *Store) Unpack(
	ctx context.Context,
	blob digest.Digest,
	format Format,
	file string,
	outside ...string,
) (digest.Digest, error) {
	name := Key(blob, format, file, outside...)

	if _, held, err := s.Tree(name); err != nil || held {
		return name, err
	}

	source, err := s.read(ctx, blob)
	if err != nil {
		return digest.Digest{}, fmt.Errorf("unpack %s: %w", blob, err)
	}

	defer source.Close() //nolint:errcheck // read only: nothing to lose at close.

	done, err := s.working(ctx, trees)
	if err != nil {
		return digest.Digest{}, err
	}

	defer done()

	work, err := os.MkdirTemp(s.temporary(trees), "tree-")
	if err != nil {
		return digest.Digest{}, fmt.Errorf("unpack %s: %w", blob, err)
	}

	// Gone once committed; this removes what a failure leaves.
	defer discard(work)

	accepted := make(map[string]bool, len(outside))
	for _, link := range outside {
		accepted[link] = true
	}

	if failed := build(source, format, file, work, terms{limits: s.limits, outside: accepted}); failed != nil {
		return digest.Digest{}, fmt.Errorf("unpack %s: %w", blob, failed)
	}

	committed, err := s.commit(trees, name, work)
	if err != nil {
		return digest.Digest{}, err
	}

	// Last, and after the rename: a directory cannot be moved once it is
	// read-only.
	// #nosec G302 -- a directory: it is entered by its execute bit.
	if err := os.Chmod(committed, sealedDirectoryMode); err != nil {
		return digest.Digest{}, fmt.Errorf("unpack %s: %w", blob, err)
	}

	return name, nil
}

// build unpacks a blob into work, as a tree's entry ready to be committed.
func build(blob *os.File, format Format, file, work string, under terms) error {
	content := filepath.Join(work, contentName)

	if err := os.Mkdir(content, directoryMode); err != nil {
		return fmt.Errorf("create the tree: %w", err)
	}

	into, err := xos.OpenRoot(content)
	if err != nil {
		return fmt.Errorf("open the tree: %w", err)
	}

	defer into.Close() //nolint:errcheck // a directory handle: nothing to lose at close.

	entries, err := unpack(format, blob, into, file, under)
	if err != nil {
		return err
	}

	if len(entries) == 0 {
		return fmt.Errorf("%w: it holds no file", ErrUnsupported)
	}

	if err := writeExecutables(filepath.Join(work, executablesName), entries); err != nil {
		return err
	}

	if err := sealDirectories(content); err != nil {
		return fmt.Errorf("make the tree read-only: %w", err)
	}

	// The entry's own directory stays writable until it is in place.
	// #nosec G302 -- a directory: it is entered by its execute bit.
	if err := os.Chmod(work, directoryMode); err != nil {
		return fmt.Errorf("prepare the tree: %w", err)
	}

	// Last: it makes durable what the steps above handed over.
	return settle(work)
}

// writeExecutables writes, read-only, the paths of the files an archive marks
// executable, in order, each quoted on a line of its own, and hands the file
// over to the disk.
func writeExecutables(path string, entries []entry) error {
	var marked []string

	for _, each := range entries {
		if each.executable {
			marked = append(marked, each.path)
		}
	}

	slices.Sort(marked)

	var listing strings.Builder

	for _, each := range marked {
		listing.WriteString(strconv.Quote(each) + "\n")
	}

	// #nosec G304 -- a path of the store's own making.
	file, err := xos.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, sealedFileMode)
	if err != nil {
		return fmt.Errorf("write the executables: %w", err)
	}

	defer file.Close() //nolint:errcheck // closed and checked below on the path that succeeds.

	if _, err := file.WriteString(listing.String()); err != nil {
		return fmt.Errorf("write the executables: %w", err)
	}

	if err := handOver(file); err != nil {
		return fmt.Errorf("write the executables: %w", err)
	}

	if err := file.Close(); err != nil {
		return fmt.Errorf("write the executables: %w", err)
	}

	return nil
}

// sealDirectories makes every directory under dir, dir included, read-only, and
// hands each over to the disk with the names it holds.
func sealDirectories(dir string) error {
	return eachDirectory(dir, func(under *os.Root, name string) error {
		if err := under.Chmod(name, sealedDirectoryMode); err != nil {
			return fmt.Errorf("seal %q: %w", name, err)
		}

		if !flushesDirectories {
			return nil
		}

		directory, err := under.Open(name)
		if err != nil {
			return fmt.Errorf("flush %q: %w", name, err)
		}

		defer directory.Close() //nolint:errcheck // read only: nothing to lose at close.

		return handOver(directory)
	})
}

// eachDirectory calls visit for every directory under dir, dir included, each named
// by its path under dir. It works through a handle on dir, so that nothing visit
// touches is outside dir, whatever links the tree holds.
func eachDirectory(dir string, visit func(under *os.Root, name string) error) error {
	under, err := xos.OpenRoot(dir)
	if err != nil {
		return fmt.Errorf("open %s: %w", dir, err)
	}

	defer under.Close() //nolint:errcheck // a directory handle: nothing to lose at close.

	err = fs.WalkDir(under.FS(), ".", func(name string, item fs.DirEntry, err error) error {
		if err != nil || !item.IsDir() {
			return err
		}

		return visit(under, name)
	})
	if err != nil {
		return fmt.Errorf("change the directories of %s: %w", dir, err)
	}

	return nil
}

// discard removes a tree's entry that was not committed, read-only directories
// included. It has nothing to report: what it leaves is under the store's
// temporary directory, and is nobody's entry.
func discard(work string) {
	// A link is removed, never followed: the directories it leads to are not
	// the store's to change.
	if info, err := os.Lstat(work); err == nil && info.IsDir() {
		_ = eachDirectory(work, func(under *os.Root, name string) error {
			return under.Chmod(name, directoryMode)
		})
	}

	_ = os.RemoveAll(work)
}

// Executables returns the paths, in a tree the store holds, of the files its
// archive marks executable, in order: what a tool can be run by.
func (s *Store) Executables(name digest.Digest) ([]string, error) {
	tree, held, err := s.Tree(name)
	if err != nil {
		return nil, err
	}

	if !held {
		return nil, fmt.Errorf("the tree %s: %w", name, fs.ErrNotExist)
	}

	// #nosec G304 -- a path of the store's own making.
	listing, err := xos.ReadFile(filepath.Join(filepath.Dir(tree), executablesName))
	if err != nil {
		return nil, fmt.Errorf("the tree %s: %w", name, err)
	}

	var executables []string

	for line := range strings.Lines(string(listing)) {
		path, err := strconv.Unquote(strings.TrimSuffix(line, "\n"))
		if err != nil {
			return nil, fmt.Errorf("the tree %s: its executables: %w", name, err)
		}

		executables = append(executables, path)
	}

	return executables, nil
}

// Programs is [Store.Executables] for a tree made for the operating system
// system, as Go names it: on Windows, where no archive marks what runs, the
// files named as programs are.
func (s *Store) Programs(name digest.Digest, system string) ([]string, error) {
	if system != windows {
		return s.Executables(name)
	}

	tree, held, err := s.Tree(name)
	if err != nil {
		return nil, err
	}

	if !held {
		return nil, fmt.Errorf("the tree %s: %w", name, fs.ErrNotExist)
	}

	under, err := xos.OpenRoot(tree)
	if err != nil {
		return nil, fmt.Errorf("open the tree %s: %w", name, err)
	}

	defer under.Close() //nolint:errcheck // a directory handle: nothing to lose at close.

	var programs []string

	err = fs.WalkDir(under.FS(), ".", func(path string, item fs.DirEntry, err error) error {
		if err == nil && item.Type().IsRegular() && strings.EqualFold(filepath.Ext(path), ".exe") {
			programs = append(programs, path)
		}

		return err
	})
	if err != nil {
		return nil, fmt.Errorf("read the tree %s: %w", name, err)
	}

	slices.Sort(programs)

	return programs, nil
}
