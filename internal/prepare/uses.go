package prepare

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	filesystem "go.farcloser.world/filesystem"
	"go.farcloser.world/filesystem/flock"
	xos "go.farcloser.world/xos"

	"github.com/forkcloser/hermetic/internal/digest"
	"github.com/forkcloser/hermetic/internal/lockfile"
	"github.com/forkcloser/hermetic/internal/platform"
	"github.com/forkcloser/hermetic/internal/project"
	"github.com/forkcloser/hermetic/internal/root"
)

// ErrUses is the error for a record of what is used that cannot be read: what
// it would have spared is not known.
var ErrUses = errors.New("read what is used")

const (
	usesVersion = 1
	usesMode    = 0o600
)

// uses is the record of the last time a working tree was prepared, and of the
// trees it runs from: what a pruning of the store spares.
type uses struct {
	Version int `json:"version"`
	// Project is the working tree, for whoever reads the record.
	Project string    `json:"project"`
	Used    time.Time `json:"used"`
	Trees   []string  `json:"trees"`
}

// use records that a project is prepared now with the trees its lock names for a
// platform. It is written before any tree is looked for, so that no tree made
// for the project is ever one that nothing names, and under the lock a pruning
// reads every record under: a pruning that did not read this one is over
// before a tree is looked for.
func (p Preparer) use(ctx context.Context, owner project.Project, lock lockfile.Lock, target platform.Platform) error {
	record := uses{Version: usesVersion, Project: owner.Dir, Used: time.Now().UTC(), Trees: []string{}}

	for _, tool := range lock.Tools {
		if asset, published := tool.Assets[target]; published {
			record.Trees = append(record.Trees, asset.Tree().String())
		}
	}

	for _, artifact := range lock.Artifacts {
		record.Trees = append(record.Trees, artifact.Asset.Tree().String())
	}

	content, err := json.MarshalIndent(record, "", "  ")
	if err != nil {
		return fmt.Errorf("record the use: %w", err)
	}

	path := p.Root.Uses(owner.Repository, owner.Dir)

	if err = os.MkdirAll(filepath.Dir(path), directoryMode); err != nil {
		return fmt.Errorf("record the use: %w", err)
	}

	done, err := using(ctx, p.Root, flock.Shared)
	if err != nil {
		return fmt.Errorf("record the use: %w", err)
	}

	defer done()

	if err := filesystem.WriteFile(path, append(content, '\n'), usesMode); err != nil {
		return fmt.Errorf("record the use: %w", err)
	}

	return nil
}

// using takes the lock of a root's records of use, as take does, and returns
// what gives it back. The wait ends with the context.
func using(
	ctx context.Context,
	under root.Root,
	take func(context.Context, string) (*flock.Lock, error),
) (func(), error) {
	path := under.Using()

	if err := os.MkdirAll(filepath.Dir(path), directoryMode); err != nil {
		return nil, fmt.Errorf("lock the records of use: %w", err)
	}

	// A lock creates nothing.
	// #nosec G304 -- a path under hermetic's root, of hermetic's own making.
	file, err := xos.OpenFile(path, os.O_RDONLY|os.O_CREATE, usesMode)
	if err == nil {
		err = file.Close()
	}

	if err != nil {
		return nil, fmt.Errorf("lock the records of use: %w", err)
	}

	held, err := take(ctx, path)
	if err != nil {
		return nil, fmt.Errorf("lock the records of use: %w", err)
	}

	return func() {
		_ = held.Unlock()
	}, nil
}

// Used is the trees that the working trees prepared under a root since a moment
// run from. A record that cannot be read is [ErrUses].
//
// Until the function it returns is called, no working tree records a use: a
// pruning removes by what the records say then, and a project prepared
// meanwhile waits, then looks for its trees in what the pruning left.
func Used(ctx context.Context, under root.Root, since time.Time) (map[digest.Digest]bool, func(), error) {
	done, err := using(ctx, under, flock.Exclusive)
	if err != nil {
		return nil, nil, err
	}

	named, err := recorded(under, since)
	if err != nil {
		done()

		return nil, nil, err
	}

	return named, done, nil
}

// recorded is what the records of use under a root name since a moment.
func recorded(under root.Root, since time.Time) (map[digest.Digest]bool, error) {
	// A directory of records that cannot be read spares nothing it would have:
	// it fails as a record does.
	records, err := under.EveryUses()
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrUses, err)
	}

	used := map[digest.Digest]bool{}

	for _, path := range records {
		record, found, err := read(path)
		if err != nil {
			return nil, err
		}

		if !found || record.Used.Before(since) {
			continue
		}

		for _, written := range record.Trees {
			tree, err := digest.Parse(written)
			if err != nil {
				return nil, fmt.Errorf("%w: %s: %w", ErrUses, path, err)
			}

			used[tree] = true
		}
	}

	return used, nil
}

// read reads one record, and reports whether it is still there.
func read(path string) (uses, bool, error) {
	content, err := xos.ReadFile(path) // #nosec G304 -- a record hermetic keeps in its own root.
	if errors.Is(err, fs.ErrNotExist) {
		return uses{}, false, nil
	}

	if err != nil {
		return uses{}, false, fmt.Errorf("%w: %w", ErrUses, err)
	}

	var record uses

	if err := json.Unmarshal(content, &record); err != nil || record.Version != usesVersion {
		return uses{}, false, fmt.Errorf("%w: %s is not a record this hermetic reads", ErrUses, path)
	}

	return record, true, nil
}
