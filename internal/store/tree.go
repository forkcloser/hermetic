package store

import (
	"bytes"
	"context"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	xos "go.farcloser.world/xos"

	"github.com/forkcloser/hermetic/internal/digest"
	"github.com/forkcloser/hermetic/internal/machine"
)

// Inside a tree's entry: what was unpacked, and its listing beside it.
const (
	contentName = "tree"
	listingName = "listing"
	// windows is the operating system whose archives mark no file executable.
	windows = "windows"
)

// Tree returns the directory of the tree with a digest, and whether the store
// holds it.
func (s *Store) Tree(name digest.Digest) (string, bool, error) {
	path, held, err := s.held(trees, name, treeIs(name))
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
// and never out of the tree: a file reached outside it would be one no digest
// vouches for.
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

	under, err := os.OpenRoot(tree)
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

	under, err := os.OpenRoot(tree)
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

// Unpack makes a tree of a blob the store holds, and returns the tree's digest: the
// same blob and format always give the same one. file names the one file of a
// [FormatNone] tree, and is ignored otherwise. An archive that cannot be a tree is
// [ErrUnsupported], [ErrUnsafe] or [ErrTooLarge], and leaves nothing in the store.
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
	source, held, err := s.Blob(blob)
	if err != nil {
		return digest.Digest{}, err
	}

	if !held {
		return digest.Digest{}, fmt.Errorf("unpack %s: %w", blob, fs.ErrNotExist)
	}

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

	name, err := build(source, format, file, work, terms{limits: s.limits, outside: accepted})
	if err != nil {
		return digest.Digest{}, fmt.Errorf("unpack %s: %w", blob, err)
	}

	committed, err := s.commit(trees, name, work, treeIs(name))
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

// build unpacks the blob at source into work, as a tree's entry ready to be
// committed, and returns the tree's digest.
func build(source string, format Format, file, work string, under terms) (digest.Digest, error) {
	content := filepath.Join(work, contentName)

	if err := os.Mkdir(content, directoryMode); err != nil {
		return digest.Digest{}, fmt.Errorf("create the tree: %w", err)
	}

	blob, err := xos.Open(source) // #nosec G304 -- a path of the store's own making.
	if err != nil {
		return digest.Digest{}, fmt.Errorf("open the blob: %w", err)
	}

	defer blob.Close() //nolint:errcheck // read only: nothing to lose at close.

	into, err := os.OpenRoot(content)
	if err != nil {
		return digest.Digest{}, fmt.Errorf("open the tree: %w", err)
	}

	defer into.Close() //nolint:errcheck // a directory handle: nothing to lose at close.

	entries, err := unpack(format, blob, into, file, under)
	if err != nil {
		return digest.Digest{}, err
	}

	if len(entries) == 0 {
		return digest.Digest{}, fmt.Errorf("%w: it holds no file", ErrUnsupported)
	}

	listing := render(entries)

	if err := writeListing(filepath.Join(work, listingName), listing); err != nil {
		return digest.Digest{}, err
	}

	if err := sealDirectories(content); err != nil {
		return digest.Digest{}, fmt.Errorf("make the tree read-only: %w", err)
	}

	// The entry's own directory stays writable until it is in place.
	// #nosec G302 -- a directory: it is entered by its execute bit.
	if err := os.Chmod(work, directoryMode); err != nil {
		return digest.Digest{}, fmt.Errorf("prepare the tree: %w", err)
	}

	// Last: it makes durable what the steps above handed over.
	if err := settle(work); err != nil {
		return digest.Digest{}, err
	}

	return digest.Of(listing), nil
}

// writeListing writes a tree's listing, read-only, and hands it over to the disk.
func writeListing(path string, listing []byte) error {
	// #nosec G304 -- a path of the store's own making.
	file, err := xos.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, sealedFileMode)
	if err != nil {
		return fmt.Errorf("write the listing: %w", err)
	}

	defer file.Close() //nolint:errcheck // closed and checked below on the path that succeeds.

	if _, err := file.Write(listing); err != nil {
		return fmt.Errorf("write the listing: %w", err)
	}

	if err := handOver(file); err != nil {
		return fmt.Errorf("write the listing: %w", err)
	}

	if err := file.Close(); err != nil {
		return fmt.Errorf("write the listing: %w", err)
	}

	return nil
}

// treeIs is the check that the entry at a path is the tree a digest names.
func treeIs(name digest.Digest) func(path string) error {
	return func(path string) error { return verifyTree(path, name) }
}

// verifyTree checks that the tree's entry at path is what name says: its listing
// has that digest, and what is on disk is what the listing says, no more and no
// less.
func verifyTree(path string, name digest.Digest) error {
	listing, err := xos.ReadFile(filepath.Join(path, listingName)) // #nosec G304 -- a path of the store's own making.
	if err != nil {
		return fmt.Errorf("%w: the tree at %s has no listing: %w", ErrCorrupt, path, err)
	}

	if found := digest.Of(listing); found != name {
		return fmt.Errorf("%w: the listing of the tree at %s has digest %s", ErrCorrupt, path, found)
	}

	listed, err := parse(listing)
	if err != nil {
		return err
	}

	found, err := scan(filepath.Join(path, contentName), listed)
	if err != nil {
		return err
	}

	if bytes.Equal(render(found), listing) {
		return nil
	}

	// The bytes above decide, and what follows only finds the words: a tree it
	// has nothing to say of is refused all the same.
	switch first, differing := differences(listed, found); differing {
	case 0:
		return fmt.Errorf("%w: the tree at %s is not what its listing says", ErrCorrupt, path)
	case 1:
		return fmt.Errorf("%w: the tree at %s is not what its listing says: %s", ErrCorrupt, path, first)
	default:
		return fmt.Errorf("%w: the tree at %s is not what its listing says: %s, the first of %d entries that differ",
			ErrCorrupt, path, first, differing)
	}
}

// scan reads the entries of a tree on disk. Where the file system keeps no
// executable bit, a file is executable when listed says so.
func scan(content string, listed []entry) ([]entry, error) {
	executable := map[string]bool{}
	for _, each := range listed {
		executable[each.path] = each.executable
	}

	var found []entry

	err := filepath.WalkDir(content, func(visited string, item fs.DirEntry, err error) error {
		if err != nil {
			return err
		}

		relative, err := filepath.Rel(content, visited)
		if err != nil {
			return fmt.Errorf("%s is not under %s: %w", visited, content, err)
		}

		name := filepath.ToSlash(relative)

		switch {
		case item.IsDir():
		case item.Type() == fs.ModeSymlink:
			target, err := os.Readlink(visited)
			if err != nil {
				return fmt.Errorf("read the link %s: %w", visited, err)
			}

			// Windows hands a target back with its own separator, and a tree
			// holds no target written with one.
			found = append(found, entry{path: name, link: true, target: filepath.ToSlash(target)})
		case item.Type().IsRegular():
			scanned, err := scanFile(visited, name, executable[name])
			if err != nil {
				return err
			}

			found = append(found, scanned)
		default:
			return fmt.Errorf("%w: %s is neither a file, a directory nor a symbolic link", ErrCorrupt, visited)
		}

		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("read the tree at %s: %w", content, err)
	}

	return found, nil
}

func scanFile(file, name string, listedExecutable bool) (entry, error) {
	content, err := digestOfFile(file)
	if err != nil {
		return entry{}, err
	}

	executable := listedExecutable

	if runtime.GOOS != windows {
		info, err := os.Lstat(file)
		if err != nil {
			return entry{}, fmt.Errorf("read %s: %w", file, err)
		}

		executable = info.Mode().Perm()&executableBits != 0
	}

	return entry{path: name, executable: executable, content: content}, nil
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
	under, err := os.OpenRoot(dir)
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
	_ = eachDirectory(work, func(under *os.Root, name string) error {
		return under.Chmod(name, directoryMode)
	})
	_ = os.RemoveAll(work)
}

// Executables returns the paths, in a tree the store holds, of its files marked
// executable, in order: what a tool can be run by.
func (s *Store) Executables(name digest.Digest) ([]string, error) {
	tree, held, err := s.Tree(name)
	if err != nil {
		return nil, err
	}

	if !held {
		return nil, fmt.Errorf("the tree %s: %w", name, fs.ErrNotExist)
	}

	listing, err := xos.ReadFile(filepath.Join(filepath.Dir(tree), listingName))
	if err != nil {
		return nil, fmt.Errorf("the tree %s: %w", name, err)
	}

	listed, err := parse(listing)
	if err != nil {
		return nil, err
	}

	var executables []string

	for _, each := range listed {
		if each.executable {
			executables = append(executables, each.path)
		}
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

	listing, err := xos.ReadFile(filepath.Join(filepath.Dir(tree), listingName))
	if err != nil {
		return nil, fmt.Errorf("the tree %s: %w", name, err)
	}

	listed, err := parse(listing)
	if err != nil {
		return nil, err
	}

	var programs []string

	for _, each := range listed {
		if !each.link && strings.EqualFold(filepath.Ext(each.path), ".exe") {
			programs = append(programs, each.path)
		}
	}

	return programs, nil
}
