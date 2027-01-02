// Package store keeps packages by digest: blobs, which are files as they were
// downloaded, and trees, which are what the store unpacked from them.
//
// The two are trusted differently. The blobs may have been written by anyone:
// their directory may be a cache another job saved. Nothing of them is trusted,
// and a blob is read whole and held to its name every time a tree is made of
// it. The trees were written by this store alone, in a directory of its
// principal's, and are trusted as that directory is: a tree is not checked
// against anything, and its directory is never restored from elsewhere.
//
// What was true of the blobs' directory before the store opened it is not
// trusted either. The store makes no link there, so one found there that leads
// out of it is someone's way to have the store write, or remove, elsewhere:
// the store reaches its directories, its lock files and its blobs there
// through a handle on the directory ([os.Root]), which follows no name out of
// it, and refuses what does.
//
// An entry is committed whole or not at all: it is written beside the store and
// renamed into place, so a reader never sees a partial one and an interrupted
// writer leaves none. An entry is read-only and never changes. Two writers of the
// same entry both succeed.
//
// # The name of a tree
//
// A tree is named by what it was made from, see [Key]: the same blob, unpacked
// the same way, is the same tree. The name is this store's own. Nothing
// compares it with anything, and no file of a project holds it.
package store

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"

	xos "go.farcloser.world/xos"

	"github.com/forkcloser/hermetic/internal/digest"
)

var (
	// ErrMismatch is the error for content that does not have the digest or the
	// size it was announced with.
	ErrMismatch = errors.New("content does not match")
	// ErrCorrupt is the error for a blob of the store that is not what its
	// name says: it is removed, and whoever wants it fetches it again.
	ErrCorrupt = errors.New("the download is not what its name says")
	// ErrUnsupported is the error for an archive hermetic cannot unpack: an
	// unknown format, an entry of a kind a tree does not hold, or a file of it
	// that does not read.
	ErrUnsupported = errors.New("unsupported archive")
	// ErrUnsafe is the error for an archive entry that would land outside its
	// tree, or reach outside it.
	ErrUnsafe = errors.New("unsafe archive entry")
	// ErrTooLarge is the error for an archive that unpacks to more than the
	// store's [Limits] allow, and for a file longer than they allow a tree,
	// archive or not.
	ErrTooLarge = errors.New("too large")
	// ErrPlace is the error for a place of the store that something other than
	// a directory is at.
	ErrPlace = errors.New("not a place for a store")
)

const (
	// A store is one principal's: nobody else reads it.
	directoryMode = 0o700
	// A file while it is written, before it is sealed.
	writingFileMode = 0o600
	// Any of them set makes a file executable.
	executableBits = 0o111
	// Modes of committed entries: nobody writes them again.
	sealedFileMode       = 0o400
	sealedExecutableMode = 0o500
	sealedDirectoryMode  = 0o500

	blobs = "blobs"
	trees = "trees"

	// What a kind keeps beside its entries, by name.
	temporaryName = "tmp"
	writersName   = "writers.lock"
	prunersName   = "pruners.lock"
)

// Store is a store on disk. [Open] makes one; it is safe for use by several
// goroutines and several processes at once.
type Store struct {
	places Places
	limits Limits
}

// Places is the directories a store is kept in.
type Places struct {
	// Trees holds the trees. Losing it is losing what is installed.
	Trees string
	// Blobs holds the blobs. It may be Trees, and it may be a directory that is
	// emptied at any time: a tree the store holds needs no blob.
	Blobs string
}

// Open returns the store kept in places, unpacking within limits. The
// directories are created when missing. What a writer that died left unfinished
// is removed.
func Open(places Places, limits Limits) (*Store, error) {
	opened := &Store{places: places, limits: limits.orDefaults()}

	if err := opened.lay(); err != nil {
		return nil, fmt.Errorf("create the store: %w", err)
	}

	for _, kind := range []string{blobs, trees} {
		if err := opened.sweep(kind); err != nil {
			return nil, err
		}
	}

	return opened, nil
}

// lay makes the directories and the lock files of a store that are not there.
// Those of the blobs are made beneath their directory: one that is there and
// leads out of it stops the store before anything is written or swept.
func (s *Store) lay() error {
	for _, each := range []string{s.kind(trees), s.temporary(trees), s.places.Blobs} {
		if err := os.MkdirAll(each, directoryMode); err != nil {
			return err //nolint:wrapcheck // wrapped by the caller.
		}
	}

	if err := errors.Join(lockFile(s.writers(trees)), lockFile(s.pruners(trees))); err != nil {
		return err
	}

	if err := s.beneath(layBlobs); err != nil {
		return err
	}

	// Made by their path, like the trees': of several callers that make one
	// file at once through a handle on its directory, macOS answers most that
	// it does not exist.
	return errors.Join(lockFile(s.writers(blobs)), lockFile(s.pruners(blobs)))
}

// layBlobs makes, beneath the directory the blobs are kept in, the directories
// the store keeps there, and refuses what is there in place of a lock file and
// is not a file: the store would follow a link there to make one.
func layBlobs(downloads *os.Root) error {
	for _, each := range []string{blobs, temporaryName} {
		if err := downloads.MkdirAll(each, directoryMode); err != nil {
			return err //nolint:wrapcheck // wrapped by beneath.
		}
	}

	return lockFiles(downloads)
}

// lockFiles refuses what is where the blobs' lock files are and is not a file.
func lockFiles(downloads *os.Root) error {
	for _, each := range []string{writersName, prunersName} {
		found, err := downloads.Lstat(each)

		switch {
		case errors.Is(err, fs.ErrNotExist):
		case err != nil:
			return err //nolint:wrapcheck // wrapped by beneath.
		case !found.Mode().IsRegular():
			return fmt.Errorf("%w: %s is not a file", ErrPlace, each)
		}
	}

	return nil
}

// beneath calls visit with a handle on the directory the blobs are kept in. A
// name reached through it that leads out of the directory is an error, which
// names the directory.
func (s *Store) beneath(visit func(downloads *os.Root) error) error {
	downloads, err := os.OpenRoot(s.places.Blobs)
	if err != nil {
		return fmt.Errorf("open the downloads: %w", err)
	}

	defer downloads.Close() //nolint:errcheck // a directory handle: nothing to lose at close.

	if err := visit(downloads); err != nil {
		return fmt.Errorf("the downloads, %s: %w", s.places.Blobs, err)
	}

	return nil
}

// under is the path of a blob's entry under the directory the blobs are kept
// in.
func under(name digest.Digest) string {
	hexadecimal := name.Hex()

	return filepath.Join(blobs, name.Algorithm(), hexadecimal[:2], hexadecimal)
}

// directories is every directory a store keeps its entries and its temporary
// files in.
func (s *Store) directories() []string {
	return []string{s.kind(blobs), s.kind(trees), s.temporary(blobs), s.temporary(trees)}
}

// Check looks at where a store is, and makes and changes nothing: what is
// there of its directories is a directory. One that is not there is not wrong,
// [Open] makes it.
func Check(places Places) error {
	looked := &Store{places: places}

	for _, each := range looked.directories() {
		if err := makeable(each); err != nil {
			return err
		}
	}

	if _, err := os.Stat(places.Blobs); err != nil {
		// Nothing is there, or makeable said what is.
		return nil //nolint:nilerr // a directory that is not there is not wrong.
	}

	err := looked.beneath(func(downloads *os.Root) error {
		for _, each := range []string{blobs, temporaryName} {
			if _, err := downloads.Stat(each); err != nil && !errors.Is(err, fs.ErrNotExist) {
				return err //nolint:wrapcheck // wrapped by beneath.
			}
		}

		return lockFiles(downloads)
	})
	if err != nil {
		return fmt.Errorf("%w: %w", ErrPlace, err)
	}

	return nil
}

// makeable reports whether a directory is there, or can be made: what is there
// of its path is as Open finds it, where a link to a directory is one, and a
// link to nothing is in the way of the directory Open would make.
func makeable(dir string) error {
	for path := dir; ; path = filepath.Dir(path) {
		found, err := os.Stat(path)

		switch {
		case err == nil && !found.IsDir():
			return fmt.Errorf("%w: %s is not a directory", ErrPlace, path)
		case err == nil:
			return nil
		case !errors.Is(err, fs.ErrNotExist) && !errors.Is(err, syscall.ENOTDIR):
			return fmt.Errorf("look at the store: %w", err)
		}

		if _, linked := os.Lstat(path); linked == nil {
			return fmt.Errorf("%w: %s is a link to nothing", ErrPlace, path)
		}

		// Nothing is there: what is above it decides.
		if path == filepath.Dir(path) {
			return nil
		}
	}
}

// base is the directory given for the blobs or for the trees.
func (s *Store) base(kind string) string {
	if kind == blobs {
		return s.places.Blobs
	}

	return s.places.Trees
}

// kind is the directory of the blobs or of the trees.
func (s *Store) kind(kind string) string {
	return filepath.Join(s.base(kind), kind)
}

// temporary is where entries of a kind are written before they are committed:
// beside them, so that committing is a rename within one file system. The blobs
// and the trees may be on two.
func (s *Store) temporary(kind string) string {
	return filepath.Join(s.base(kind), temporaryName)
}

// entry is where the entry of a kind with a digest is, committed or not.
func (s *Store) entry(kind string, name digest.Digest) string {
	hexadecimal := name.Hex()

	return filepath.Join(s.kind(kind), name.Algorithm(), hexadecimal[:2], hexadecimal)
}

// held reports whether the store holds a committed entry, and where. It reads
// nothing of it.
func (s *Store) held(kind string, name digest.Digest) (string, bool, error) {
	// No digest names no entry.
	if name.IsZero() {
		return "", false, nil
	}

	path := s.entry(kind, name)

	_, err := os.Lstat(path)
	if kind == blobs {
		// A name that leads out of the blobs' directory is nobody's blob.
		err = s.beneath(func(downloads *os.Root) error {
			_, looked := downloads.Lstat(under(name))

			return looked //nolint:wrapcheck // wrapped by beneath.
		})
	}

	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return "", false, nil
		}

		return "", false, fmt.Errorf("look for %s in the store: %w", name, err)
	}

	return path, true, nil
}

// place puts a finished blob under its name once a rename there was refused,
// and is nil when the name holds the blob. A file takes the place of a file
// and of nothing else, and on Windows of no read-only file, which a blob is:
// another writer of the same blob put one there a moment ago. What is there
// stands only when it is read and is what its name says; anything else is
// removed and the place taken, and a writer that came meanwhile is met again.
func (s *Store) place(name digest.Digest, finished, path string, refused error) error {
	const rounds = 4

	for range rounds {
		if file, found, err := opened(path); err == nil && file != nil {
			_ = file.Close()

			if found == name {
				return nil
			}
		}

		if _, gone := s.remove(blobs, name, path, sealedFileMode); gone != nil {
			return errors.Join(refused, gone)
		}

		if refused = xos.Rename(finished, path); refused == nil {
			return nil
		}
	}

	return refused //nolint:wrapcheck // wrapped by commit, which names the blob.
}

// commit renames a finished entry into place, and makes it durable there. A
// blob takes its name from whatever is there, see [Store.place]. A tree
// already there stands: this store made both from the same blob.
func (s *Store) commit(kind string, name digest.Digest, finished string) (string, error) {
	path := s.entry(kind, name)

	made := os.MkdirAll(filepath.Dir(path), directoryMode)
	if kind == blobs {
		made = s.beneath(func(downloads *os.Root) error {
			return downloads.MkdirAll(filepath.Dir(under(name)), directoryMode)
		})
	}

	if made != nil {
		return "", fmt.Errorf("commit %s to the store: %w", name, made)
	}

	err := xos.Rename(finished, path)
	if err != nil && kind == blobs {
		err = s.place(name, finished, path, err)
	}

	if err != nil {
		if there, held, looked := s.held(kind, name); kind == trees && looked == nil && held {
			return there, nil
		}

		return "", fmt.Errorf("commit %s to the store: %w", name, err)
	}

	if err := settle(filepath.Dir(path)); err != nil {
		return "", err
	}

	return path, nil
}
