package store

import (
	"fmt"
	"io"
	"os"

	"github.com/forkcloser/hermetic/internal/digest"
)

// Blob returns the path of the blob with a digest, and whether the store holds it.
func (s *Store) Blob(name digest.Digest) (string, bool, error) {
	return s.held(blobs, name, func(path string) error {
		found, err := digestOfFile(path)
		if err != nil {
			return err
		}

		if found != name {
			return fmt.Errorf("%w: the blob at %s has digest %s", ErrCorrupt, path, found)
		}

		return nil
	})
}

// PutBlob stores content, which must have the digest name and be size bytes long,
// and returns the blob's path. Content that is not what was announced is
// [ErrMismatch], and leaves nothing in the store. At most size bytes and one are
// read.
func (s *Store) PutBlob(content io.Reader, name digest.Digest, size int64) (string, error) {
	if path, held, err := s.Blob(name); err != nil || held {
		return path, err
	}

	file, err := os.CreateTemp(s.temporary(), "blob-")
	if err != nil {
		return "", fmt.Errorf("store %s: %w", name, err)
	}

	// Gone once committed; this removes what a failure leaves.
	defer os.Remove(file.Name()) //nolint:errcheck // a committed blob is no longer there to remove.
	defer file.Close()           //nolint:errcheck // closed and checked below on the path that commits.

	hashed := digest.NewHash()

	written, err := io.Copy(io.MultiWriter(file, hashed), io.LimitReader(content, size+1))
	if err != nil {
		return "", fmt.Errorf("store %s: %w", name, err)
	}

	if written > size {
		return "", fmt.Errorf("%w: %s is longer than the %d bytes announced", ErrMismatch, name, size)
	}

	if written < size {
		return "", fmt.Errorf("%w: %s is %d bytes, not the %d announced", ErrMismatch, name, written, size)
	}

	if found := digest.FromHash(hashed); found != name {
		return "", fmt.Errorf("%w: expected %s, received %s", ErrMismatch, name, found)
	}

	if err := finish(file); err != nil {
		return "", fmt.Errorf("store %s: %w", name, err)
	}

	return s.commit(blobs, name, file.Name())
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
	file, err := os.Open(path) // #nosec G304 -- a path of the store's own making.
	if err != nil {
		return digest.Digest{}, fmt.Errorf("hash %s: %w", path, err)
	}

	defer file.Close() //nolint:errcheck // read only: nothing to lose at close.

	hashed := digest.NewHash()

	if _, err := io.Copy(hashed, file); err != nil {
		return digest.Digest{}, fmt.Errorf("hash %s: %w", path, err)
	}

	return digest.FromHash(hashed), nil
}
