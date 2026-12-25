package store

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
)

// Scratch returns a store of its own that holds nothing, unpacks within this
// one's limits, and is gone, with whatever was added to it, when the function
// it returns is called: nothing added to it is ever an entry of this store. It
// is for what is fetched to be looked at and not kept.
//
// It is kept in this store's temporary directories, the blobs with the blobs
// and the trees with the trees, and its holder is a writer of both for as long
// as it lasts: one that dies leaves it to the next sweep, as it does a file it
// had not committed.
func (s *Store) Scratch(ctx context.Context) (*Store, func(), error) {
	var undo []func()

	// Last made, first gone: the directories go while the locks that keep a
	// sweep from them are still held.
	gone := func() {
		for _, each := range slices.Backward(undo) {
			each()
		}
	}

	work := map[string]string{}

	for _, kind := range []string{blobs, trees} {
		done, err := s.working(ctx, kind)
		if err != nil {
			gone()

			return nil, nil, err
		}

		undo = append(undo, done)

		dir, err := os.MkdirTemp(s.temporary(kind), "scratch-")
		if err != nil {
			gone()

			return nil, nil, fmt.Errorf("make a scratch store: %w", err)
		}

		undo = append(undo, func() { discard(dir) })

		work[kind] = dir
	}

	// The records are beside the trees, and inside neither place.
	scratch, err := Open(Places{
		Trees:    filepath.Join(work[trees], "held"),
		Blobs:    work[blobs],
		Verified: filepath.Join(work[trees], "verified"),
	}, s.limits)
	if err != nil {
		gone()

		return nil, nil, err
	}

	return scratch, gone, nil
}
