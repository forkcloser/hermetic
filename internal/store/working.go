package store

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"go.farcloser.world/filesystem/flock"
	xos "go.farcloser.world/xos"

	"github.com/forkcloser/hermetic/internal/digest"
)

// Whoever writes entries of a kind holds a shared lock on that kind's writers
// file for as long as it has anything in the kind's temporary directory. So when
// that lock can be had alone, nobody is writing, and whatever the directory
// holds was left by a writer that died. The file is beside the directory, not in
// it: a sweep empties the directory.

// writers is the lock file of the writers of a kind.
func (s *Store) writers(kind string) string {
	return filepath.Join(s.base(kind), "writers.lock")
}

// lockFile makes the file a lock is taken on, when it is not there: a lock
// creates nothing.
func lockFile(path string) error {
	// #nosec G304 -- a path of the store's own making.
	file, err := xos.OpenFile(path, os.O_RDONLY|os.O_CREATE, writingFileMode)
	if err != nil {
		return err //nolint:wrapcheck // wrapped by each caller, which says what the lock is for.
	}

	return file.Close() //nolint:wrapcheck // as above.
}

// working takes the lock of the writers of a kind, and returns what gives it back.
// The one holder that keeps a writer out is a sweep, and the wait ends with the
// context.
func (s *Store) working(ctx context.Context, kind string) (func(), error) {
	lock, err := flock.Shared(ctx, s.writers(kind))
	if err != nil {
		return nil, fmt.Errorf("lock the store: %w", err)
	}

	return func() {
		_ = lock.Unlock()
	}, nil
}

// A pruning holds the pruners file of a kind alone, so an entry leaves the store
// by one hand. A rename is not enough to decide between two: Windows moves the
// file a handle was opened on, wherever it is by then, and two prunings each
// moved one entry, the second out of the first's hands.

// pruners is the lock file of the prunings of a kind.
func (s *Store) pruners(kind string) string {
	return filepath.Join(s.base(kind), "pruners.lock")
}

// pruning takes the lock of the prunings of a kind, alone, then the writers'
// as any writer does, and returns what gives both back. The wait ends with the
// context.
func (s *Store) pruning(ctx context.Context, kind string) (func(), error) {
	alone, err := flock.Exclusive(ctx, s.pruners(kind))
	if err != nil {
		return nil, fmt.Errorf("lock the store: %w", err)
	}

	done, err := s.working(ctx, kind)
	if err != nil {
		_ = alone.Unlock()

		return nil, err
	}

	return func() {
		done()

		_ = alone.Unlock()
	}, nil
}

// sweep removes what dead writers left, unless a writer is alive: it cannot tell
// one's from the other's, and what is left waits for a later sweep.
func (s *Store) sweep(kind string) error {
	lock, err := flock.TryExclusive(s.writers(kind))
	if errors.Is(err, flock.ErrLockWouldBlock) {
		return nil
	}

	if err != nil {
		return fmt.Errorf("lock the store: %w", err)
	}

	defer lock.Unlock() //nolint:errcheck // closing it gives it back, whatever this returns.

	left, err := xos.ReadDir(s.temporary(kind))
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
// correct entry. A wait ends with the context: the holder may be fetching and
// unpacking the entry, for as long as that takes.
func (s *Store) Reserve(ctx context.Context, name digest.Digest) (func(), error) {
	done, err := s.working(ctx, trees)
	if err != nil {
		return nil, err
	}

	path := filepath.Join(s.temporary(trees), "reserved-"+name.Algorithm()+"-"+name.Hex())

	if made := lockFile(path); made != nil {
		done()

		return nil, fmt.Errorf("reserve %s: %w", name, made)
	}

	lock, err := flock.Exclusive(ctx, path)
	if err != nil {
		done()

		return nil, fmt.Errorf("reserve %s: %w", name, err)
	}

	return func() {
		_ = lock.Unlock()

		done()
	}, nil
}
