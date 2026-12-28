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
func (s *Store) Digest(name digest.Digest, into io.Writer) error {
	path, held, err := s.Blob(name)
	if err != nil {
		return err
	}

	if !held {
		return fmt.Errorf("%w: the store does not hold %s", fs.ErrNotExist, name)
	}

	file, err := xos.Open(path) // #nosec G304 -- a blob of the store, named by its digest.
	if err != nil {
		return fmt.Errorf("read %s: %w", name, err)
	}

	defer file.Close() //nolint:errcheck // read only: nothing is lost by a close that fails.

	if _, err := io.Copy(into, file); err != nil {
		return fmt.Errorf("read %s: %w", name, err)
	}

	return nil
}

// Blob returns the path of the blob with a digest, and whether the store holds it.
func (s *Store) Blob(name digest.Digest) (string, bool, error) {
	return s.held(blobs, name, blobIs(name))
}

// blobIs is the check that the file at a path is the blob a digest names.
func blobIs(name digest.Digest) func(path string) error {
	return func(path string) error {
		found, err := digestOfFile(path)
		if err != nil {
			return err
		}

		if found != name {
			return fmt.Errorf("%w: the blob at %s has digest %s", ErrCorrupt, path, found)
		}

		return nil
	}
}

// PutBlob stores content, which must have the digest name and be size bytes long,
// and returns the blob's path. Content that is not what was announced is
// [ErrMismatch], and leaves nothing in the store. At most size bytes and one are
// read.
func (s *Store) PutBlob(ctx context.Context, content io.Reader, name digest.Digest, size int64) (string, error) {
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
func (s *Store) AddBlob(ctx context.Context, content io.Reader) (digest.Digest, int64, error) {
	stored, err := s.write(ctx, content, func(written) error { return nil })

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

	received.path, err = s.commit(blobs, received.name, file.Name(), blobIs(received.name))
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

// digestOfFile is the digest of a file's content.
func digestOfFile(path string) (digest.Digest, error) {
	file, err := xos.Open(path) // #nosec G304 -- a path of the store's own making.
	if err != nil {
		return digest.Digest{}, fmt.Errorf("hash %s: %w", path, err)
	}

	defer file.Close() //nolint:errcheck // read only: nothing to lose at close.

	hashed := digest.NewHash()

	if _, err := io.Copy(hashed, file); err != nil {
		return digest.Digest{}, fmt.Errorf("hash %s: %w", path, err)
	}

	return hashed.Digest(), nil
}
