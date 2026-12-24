package resolve

import (
	"bytes"
	"context"
	"fmt"
	"strings"

	"github.com/forkcloser/hermetic/internal/drawn"
	"github.com/forkcloser/hermetic/internal/lockfile"
	"github.com/forkcloser/hermetic/internal/manifest"
)

// Again resolves one package of a manifest from its sources, as writing the lock
// does, for every platform: fetched, authenticated by every piece of evidence
// the entry names, unpacked. It writes nothing, and reports as [ErrUnverified]
// a result that is not what the lock records: what a publisher serves today is
// then not what was locked.
//
// The package is a tool or an artifact of the manifest, which the lock resolves:
// the caller checked both.
func (r Resolver) Again(ctx context.Context, from manifest.Manifest, locked lockfile.Lock, name string) error {
	empty := func() lockfile.Lock {
		return lockfile.Lock{Tools: map[string]lockfile.Tool{}, Artifacts: map[string]lockfile.Artifact{}}
	}

	recorded, found := empty(), empty()

	if entry, tool := from.Tools[name]; tool {
		resolved, err := r.tool(ctx, name, entry, entry.For(from.Platforms))
		if err != nil {
			return err
		}

		recorded.Tools[name], found.Tools[name] = locked.Tools[name], resolved
	} else {
		resolved, err := r.artifact(ctx, name, from.Artifacts[name])
		if err != nil {
			return err
		}

		recorded.Artifacts[name], found.Artifacts[name] = locked.Artifacts[name], resolved
	}

	// The lock's own form is canonical: two entries are the same when they are
	// written the same.
	if was, is := recorded.Render(), found.Render(); !bytes.Equal(was, is) {
		rows := append([]string{"locked:"}, written(was)...)
		rows = append(append(rows, "today:"), written(is)...)

		return drawn.Rows(
			fmt.Errorf("%w: %s resolves today to what the lock does not record", ErrUnverified, name),
			rows...,
		)
	}

	return nil
}

// written is the rows of a lock as it is rendered.
func written(lock []byte) []string {
	return strings.Split(strings.TrimSuffix(string(lock), "\n"), "\n")
}
