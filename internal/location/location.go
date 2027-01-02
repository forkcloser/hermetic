// Package location makes the directories a project names for its tools to
// write to, each beneath the root it is under and nowhere else.
package location

import (
	"fmt"
	"os"
	"path/filepath"

	xos "go.farcloser.world/xos"
)

// mode is the mode of a directory made for a project's tools to write to, and
// of its root when that is made too: its principal's alone.
const mode = 0o700

// Location is a directory a project's tools write to.
type Location struct {
	// Root is the directory the location is under: the project's, or one of
	// the two the root of hermetic keeps for it.
	Root string `json:"root"`
	// Under is the location's path beneath its root, written with "/".
	Under string `json:"under"`
}

// Dir is the directory, as its path is written.
func (l Location) Dir() string {
	return filepath.Join(l.Root, filepath.FromSlash(l.Under))
}

// Make makes the directory, and its root when that is not there.
//
// It is made beneath the root: a symbolic link on the way that leads out of
// the root, or is absolute, is not followed, and the directory is refused. A
// working tree can carry such a link, and what is made past it would be made
// wherever the link says.
func (l Location) Make() error {
	if err := os.MkdirAll(l.Root, mode); err != nil {
		return fmt.Errorf("make %s: %w", l.Root, err)
	}

	root, err := xos.OpenRoot(l.Root)
	if err != nil {
		return fmt.Errorf("make %s: %w", l.Dir(), err)
	}

	defer func() { _ = root.Close() }()

	if err := root.MkdirAll(filepath.FromSlash(l.Under), mode); err != nil {
		return fmt.Errorf("make %s beneath %s, through no link that leaves it: %w", l.Under, l.Root, err)
	}

	return nil
}
