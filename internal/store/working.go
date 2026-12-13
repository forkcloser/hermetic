package store

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/mycophonic/primordium/filesystem/flock"

	"github.com/forkcloser/hermetic/internal/digest"
)

// Whoever writes entries of a kind holds a shared lock on that kind's temporary
// directory for as long as it has anything there. So when that lock can be had alone, nobody is
// writing, and whatever the directory holds was left by a writer that died.

// working takes the lock of the writers of a kind, and returns what gives it back.
func (s *Store) working(kind string) (func(), error) {
	lock, err := flock.ReadOnlyLock(s.temporary(kind))
	if err != nil {
		return nil, fmt.Errorf("lock the store: %w", err)
	}

	return func() {
		_ = flock.Unlock(lock)
	}, nil
}

// sweep removes what dead writers left, unless a writer is alive: it cannot tell
// one's from the other's, and what is left waits for a later sweep.
func (s *Store) sweep(kind string) error {
	lock, err := flock.TryLock(s.temporary(kind))
	if errors.Is(err, flock.ErrLockWouldBlock) {
		return nil
	}

	if err != nil {
		return fmt.Errorf("lock the store: %w", err)
	}

	defer flock.Unlock(lock) //nolint:errcheck // closing it gives it back, whatever this returns.

	left, err := os.ReadDir(s.temporary(kind))
	if err != nil {
		return fmt.Errorf("sweep the store: %w", err)
	}

	for _, each := range left {
		discard(filepath.Join(s.temporary(kind), each.Name()))
	}

	return nil
}

// Reserve waits until no other caller has reserved the entry with a digest, then
// holds it until the function it returns is called. It is how two processes that
// want the same missing entry avoid both making it: the second waits, and finds it
// held. Nothing requires it: a writer that reserved nothing still commits a
// correct entry.
func (s *Store) Reserve(name digest.Digest) (func(), error) {
	done, err := s.working(trees)
	if err != nil {
		return nil, err
	}

	path := filepath.Join(s.temporary(trees), "reserved-"+name.Algorithm()+"-"+name.Hex())

	// #nosec G304 -- a path of the store's own making.
	file, err := os.OpenFile(path, os.O_RDONLY|os.O_CREATE, writingFileMode)
	if err == nil {
		err = file.Close()
	}

	if err != nil {
		done()

		return nil, fmt.Errorf("reserve %s: %w", name, err)
	}

	lock, err := flock.Lock(path)
	if err != nil {
		done()

		return nil, fmt.Errorf("reserve %s: %w", name, err)
	}

	return func() {
		_ = flock.Unlock(lock)

		done()
	}, nil
}
