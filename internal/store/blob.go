package store

import (
	"context"
	"fmt"
	"io"
	"io/fs"
	"os"

	xos "go.farcloser.world/xos"

	"github.com/forkcloser/hermetic/internal/digest"
)

// Digest writes the blob with a digest to a hash of the caller's, for evidence
// that signs another digest of the file than the one that names it here.
func (s *Store) Digest(ctx context.Context, name digest.Digest, into io.Writer) error {
	// Evidence is verified of the file its lock entry names, so of a blob that
	// is what its name says, like any other use of one.
	file, err := s.read(ctx, name)
	if err != nil {
		return err
	}

	defer file.Close() //nolint:errcheck // read only: nothing is lost by a close that fails.

	if _, err := io.Copy(into, file); err != nil {
		return fmt.Errorf("read %s: %w", name, err)
	}

	return nil
}

// Blob returns the path of the blob with a digest, and whether the store holds
// one under that name. It vouches for nothing: what a blob is, is read when a
// tree is made of it.
func (s *Store) Blob(name digest.Digest) (string, bool, error) {
	return s.held(blobs, name)
}

// PutBlob stores content, which must have the digest name and be size bytes long,
// and returns the blob's path. A size past [Limits.TreeBytes] is [ErrTooLarge],
// and nothing is read. Content that is not what was announced is [ErrMismatch],
// and leaves nothing in the store. At most size bytes and one are read.
func (s *Store) PutBlob(ctx context.Context, content io.Reader, name digest.Digest, size int64) (string, error) {
	if most := s.limits.TreeBytes; size > most {
		return "", fmt.Errorf("%w: %s is announced as %d bytes, and a package holds %d at most",
			ErrTooLarge, name, size, most)
	}

	if path, held, err := s.Blob(name); err != nil || held {
		return path, err
	}

	stored, err := s.write(ctx, io.LimitReader(content, size+1), func(received written) error {
		switch {
		case received.size > size:
			return fmt.Errorf("%w: %s is longer than the %d bytes announced", ErrMismatch, name, size)
		case received.size < size:
			return fmt.Errorf("%w: %s is %d bytes, not the %d announced", ErrMismatch, name, received.size, size)
		case received.name != name:
			return fmt.Errorf("%w: expected %s, received %s", ErrMismatch, name, received.name)
		default:
			return nil
		}
	})

	return stored.path, err
}

// AddBlob stores content nobody announced, and returns its digest and its size:
// what it is, is what it will be held to from then on.
//
// Nobody said how long it is, and whoever serves it may never end it. It is
// held to [Limits.TreeBytes], the length a tree is held to, whether or not it
// is unpacked: a longer file is stored by no command. Past it the content is
// [ErrTooLarge], and leaves nothing in the store. At most that and one byte are
// read.
func (s *Store) AddBlob(ctx context.Context, content io.Reader) (digest.Digest, int64, error) {
	most := s.limits.TreeBytes

	stored, err := s.write(ctx, io.LimitReader(content, most+1), func(received written) error {
		if received.size > most {
			return fmt.Errorf("%w: it is longer than %d bytes, the most a package holds", ErrTooLarge, most)
		}

		return nil
	})

	return stored.name, stored.size, err
}

// written is content as it was received: its digest, its size and, once it is a
// blob of the store, its path.
type written struct {
	name digest.Digest
	size int64
	path string
}

// write stores content as the blob its digest names, once accept has seen what
// was received. A failure leaves nothing in the store.
func (s *Store) write(ctx context.Context, content io.Reader, accept func(written) error) (written, error) {
	done, err := s.working(ctx, blobs)
	if err != nil {
		return written{}, err
	}

	defer done()

	file, err := xos.CreateTemp(s.temporary(blobs), "blob-")
	if err != nil {
		return written{}, fmt.Errorf("store a blob: %w", err)
	}

	// Gone once committed; this removes what a failure leaves.
	defer os.Remove(file.Name()) //nolint:errcheck // a committed blob is no longer there to remove.
	defer file.Close()           //nolint:errcheck // closed and checked below on the path that commits.

	hashed := digest.NewHash()

	size, err := io.Copy(io.MultiWriter(file, hashed), content)
	if err != nil {
		return written{}, fmt.Errorf("store a blob: %w", err)
	}

	received := written{name: hashed.Digest(), size: size}

	if refused := accept(received); refused != nil {
		return written{}, refused
	}

	if failed := finish(file); failed != nil {
		return written{}, fmt.Errorf("store %s: %w", received.name, failed)
	}

	received.path, err = s.commit(blobs, received.name, file.Name())
	if err != nil {
		return written{}, err
	}

	return received, nil
}

// finish makes a written file durable and read-only, and closes it.
func finish(file *os.File) error {
	if err := file.Chmod(sealedFileMode); err != nil {
		return fmt.Errorf("make %s read-only: %w", file.Name(), err)
	}

	if err := file.Sync(); err != nil {
		return fmt.Errorf("sync %s: %w", file.Name(), err)
	}

	if err := file.Close(); err != nil {
		return fmt.Errorf("close %s: %w", file.Name(), err)
	}

	return nil
}

// read is the blob with a digest, open at its first byte, once it was read
// whole and found to be what its name says. What is under that name and is
// not that is removed, and is [ErrCorrupt]: whoever wrote the blobs, nothing
// is made of one unread.
func (s *Store) read(ctx context.Context, name digest.Digest) (*os.File, error) {
	path, held, err := s.Blob(name)
	if err != nil {
		return nil, err
	}

	if !held {
		return nil, fmt.Errorf("%w: the store does not hold %s", fs.ErrNotExist, name)
	}

	file, found, err := opened(path)
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", name, err)
	}

	if found == name {
		return file, nil
	}

	if file != nil {
		_ = file.Close()
	}

	done, err := s.working(ctx, blobs)
	if err != nil {
		return nil, err
	}

	defer done()

	if _, gone := s.remove(blobs, name, path, sealedFileMode); gone != nil {
		return nil, fmt.Errorf("%w: %s, which could not be removed: %w", ErrCorrupt, name, gone)
	}

	return nil, fmt.Errorf("%w: %s, which was removed", ErrCorrupt, name)
}

// opened is the regular file at a path, open at its first byte, with the
// digest of what it holds. What is unpacked is what was read: it is read
// from the file this returns, never from its name again. Anything else at
// the path is no file, and no digest.
func opened(path string) (*os.File, digest.Digest, error) {
	if info, err := os.Lstat(path); err != nil || !info.Mode().IsRegular() {
		return nil, digest.Digest{}, err //nolint:wrapcheck // the caller names the blob.
	}

	file, err := xos.Open(path) // #nosec G304 -- a path of the store's own making.
	if err != nil {
		return nil, digest.Digest{}, err //nolint:wrapcheck // as above.
	}

	hashed := digest.NewHash()

	_, err = io.Copy(hashed, file)
	if err == nil {
		_, err = file.Seek(0, io.SeekStart)
	}

	if err != nil {
		_ = file.Close()

		return nil, digest.Digest{}, err //nolint:wrapcheck // as above.
	}

	return file, hashed.Digest(), nil
}
