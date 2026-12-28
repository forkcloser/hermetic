// Package store keeps packages by digest: blobs, which are files as they were
// downloaded, and trees, which are archives unpacked.
//
// An entry is committed whole or not at all: it is written beside the store, checked,
// and renamed into place, so a reader never sees a partial one and an interrupted
// writer leaves none. An entry is read-only and never changes. Two writers of the
// same entry both succeed, and the entry is the first's. It is on disk before the
// store records that it holds it, so no power loss leaves a record of an entry
// that is not whole.
//
// The store may be restored from a cache that another job wrote. So it records,
// outside itself, which entries it checked here: an entry with no such record is
// hashed against its name before it is handed out, and one that does not match is
// [ErrCorrupt].
//
// # The digest of a tree
//
// A tree's digest is defined on what the archive holds, not on a file system, so
// that it is the same on every host. It is the digest of the tree's listing: one
// line per regular file and per symbolic link, sorted by path as bytes, each ended
// by a newline, its fields separated by tabs.
//
//	f	x	sha256:<64 hex digits>	"bin/tool"
//	f	-	sha256:<64 hex digits>	"share/doc/README"
//	l	"../bin/tool"	"libexec/tool"
//
// A file's line holds "x" when any of its executable bits is set and "-" otherwise,
// then the SHA-256 of its content; a link's line holds its target as written. Paths
// and targets are quoted as Go strings and use "/". Directories are not listed: they
// are what the paths imply, and an empty one does not exist.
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
	// ErrCorrupt is the error for an entry of the store that is not what its
	// name says.
	ErrCorrupt = errors.New("store entry is corrupt")
	// ErrUnsupported is the error for an archive hermetic cannot unpack: an
	// unknown format, or an entry of a kind a tree does not hold.
	ErrUnsupported = errors.New("unsupported archive")
	// ErrUnsafe is the error for an archive entry that would land outside its
	// tree, or reach outside it.
	ErrUnsafe = errors.New("unsafe archive entry")
	// ErrTooLarge is the error for an archive that unpacks to more than the
	// store's [Limits] allow.
	ErrTooLarge = errors.New("archive too large")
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
	// Verified records what this store checked itself. It must be inside neither
	// of the others.
	Verified string
}

// Open returns the store kept in places, unpacking within limits. The
// directories are created when missing. What a writer that died left unfinished
// is removed.
func Open(places Places, limits Limits) (*Store, error) {
	opened := &Store{places: places, limits: limits.orDefaults()}

	for _, each := range opened.directories() {
		if err := os.MkdirAll(each, directoryMode); err != nil {
			return nil, fmt.Errorf("create the store: %w", err)
		}
	}

	for _, kind := range []string{blobs, trees} {
		if err := errors.Join(lockFile(opened.writers(kind)), lockFile(opened.pruners(kind))); err != nil {
			return nil, fmt.Errorf("create the store: %w", err)
		}

		if err := opened.sweep(kind); err != nil {
			return nil, err
		}
	}

	return opened, nil
}

// directories is every directory a store keeps its entries, its temporary
// files and its records in.
func (s *Store) directories() []string {
	return []string{
		s.kind(blobs), s.kind(trees), s.temporary(blobs), s.temporary(trees),
		filepath.Join(s.places.Verified, blobs), filepath.Join(s.places.Verified, trees),
	}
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
	return filepath.Join(s.base(kind), "tmp")
}

// entry is where the entry of a kind with a digest is, committed or not.
func (s *Store) entry(kind string, name digest.Digest) string {
	hexadecimal := name.Hex()

	return filepath.Join(s.kind(kind), name.Algorithm(), hexadecimal[:2], hexadecimal)
}

// mark is the record that this store checked an entry itself.
func (s *Store) mark(kind string, name digest.Digest) string {
	return filepath.Join(s.places.Verified, kind, name.Algorithm(), name.Hex())
}

// held reports whether the store holds a committed entry, checking it against its
// name first when nothing records that this store did. check returns nil for an
// entry that is what name says.
func (s *Store) held(kind string, name digest.Digest, check func(path string) error) (string, bool, error) {
	// No digest names no entry.
	if name.IsZero() {
		return "", false, nil
	}

	path := s.entry(kind, name)

	if _, err := os.Lstat(path); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return "", false, nil
		}

		return "", false, fmt.Errorf("look for %s in the store: %w", name, err)
	}

	if _, err := os.Lstat(s.mark(kind, name)); err == nil {
		return path, true, nil
	}

	if err := check(path); err != nil {
		return "", false, err
	}

	if err := persist(path); err != nil {
		return "", false, err
	}

	if err := s.record(kind, name); err != nil {
		return "", false, err
	}

	return path, true, nil
}

// record marks an entry as checked by this store. A mark already there is
// another writer's, and says the same.
func (s *Store) record(kind string, name digest.Digest) error {
	path := s.mark(kind, name)

	if err := os.MkdirAll(filepath.Dir(path), directoryMode); err != nil {
		return fmt.Errorf("record %s as verified: %w", name, err)
	}

	// #nosec G304 -- a path of the store's own making.
	mark, err := xos.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, sealedFileMode)
	if errors.Is(err, fs.ErrExist) {
		return nil
	}

	if err != nil {
		return fmt.Errorf("record %s as verified: %w", name, err)
	}

	if err := mark.Close(); err != nil {
		return fmt.Errorf("record %s as verified: %w", name, err)
	}

	return nil
}

// commit renames a finished entry into place. An entry already there stands, as
// what check finds it to be: see [Store.held].
func (s *Store) commit(
	kind string,
	name digest.Digest,
	finished string,
	check func(path string) error,
) (string, error) {
	path := s.entry(kind, name)

	if err := os.MkdirAll(filepath.Dir(path), directoryMode); err != nil {
		return "", fmt.Errorf("commit %s to the store: %w", name, err)
	}

	if err := xos.Rename(finished, path); err != nil {
		// The entry there is not the one just written, and may be one nobody
		// here wrote: recorded as checked unread, a restored entry would be
		// trusted for what the finished one is.
		there, held, checked := s.held(kind, name, check)

		switch {
		case checked != nil:
			return "", checked
		case !held:
			return "", fmt.Errorf("commit %s to the store: %w", name, err)
		default:
			return there, nil
		}
	}

	// The entry is durable under its name before anything says it was checked.
	if err := settle(filepath.Dir(path)); err != nil {
		return "", err
	}

	if err := s.record(kind, name); err != nil {
		return "", err
	}

	return path, nil
}
