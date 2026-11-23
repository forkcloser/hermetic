// Package resolve turns what a manifest decides into what a lock records: for each
// tool and each platform, it fetches the file the manifest's entry describes, and
// records what that file is, what it unpacks to, and where each name it provides is
// in that tree.
//
// Nothing here verifies who published a file: this build has no verifier yet. So a
// tool is resolved only when its entry gives authenticity up, by name and with a
// reason, and any other is refused. Resolving never makes that decision for the
// manifest.
package resolve

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"slices"

	"github.com/forkcloser/hermetic/internal/fetch"
	"github.com/forkcloser/hermetic/internal/lockfile"
	"github.com/forkcloser/hermetic/internal/manifest"
	"github.com/forkcloser/hermetic/internal/platform"
	"github.com/forkcloser/hermetic/internal/store"
)

var (
	// ErrUnverified is the error for a tool nothing can authenticate, whose
	// entry does not give authenticity up.
	ErrUnverified = errors.New("nothing authenticates the tool")
	// ErrDescription is the error for an entry that does not describe what the
	// publisher serves.
	ErrDescription = errors.New("the entry does not match what is published")
)

// Resolver resolves tools into a store.
type Resolver struct {
	// Store receives every file fetched, and its tree.
	Store *store.Store
	// Fetch gets the files.
	Fetch *fetch.Client
	// Report is told what is being fetched, one line at a time.
	Report func(line string)
}

// Lock returns the lock for a manifest. A tool that previous already resolves for
// what the manifest decides today is kept as it is; the others are resolved, for
// every platform of the manifest. A tool the manifest no longer has is dropped.
func (r Resolver) Lock(ctx context.Context, from manifest.Manifest, previous lockfile.Lock) (lockfile.Lock, error) {
	lock := lockfile.Lock{Tools: map[string]lockfile.Tool{}}

	for _, name := range slices.Sorted(maps.Keys(from.Tools)) {
		entry := from.Tools[name]

		if kept, current := keep(previous.Tools[name], entry, from.Platforms); current {
			lock.Tools[name] = kept

			continue
		}

		resolved, err := r.tool(ctx, name, entry, from.Platforms)
		if err != nil {
			return lockfile.Lock{}, err
		}

		lock.Tools[name] = resolved
	}

	return lock, nil
}

// keep returns what was locked for a tool, for the manifest's platforms alone,
// and whether it is still what the entry decides.
func keep(locked lockfile.Tool, entry manifest.Tool, platforms []platform.Platform) (lockfile.Tool, bool) {
	if locked.Decision != entry.Decision() || locked.Version != entry.Version {
		return lockfile.Tool{}, false
	}

	kept := lockfile.Tool{
		Version:  locked.Version,
		Decision: locked.Decision,
		Assets:   map[platform.Platform]lockfile.Asset{},
	}

	for _, target := range platforms {
		asset, resolved := locked.Assets[target]
		if !resolved {
			return lockfile.Tool{}, false
		}

		kept.Assets[target] = asset
	}

	return kept, true
}

func (r Resolver) tool(
	ctx context.Context,
	name string,
	entry manifest.Tool,
	platforms []platform.Platform,
) (lockfile.Tool, error) {
	if _, optedOut := entry.OptOut[manifest.OptOutAuthenticity]; !optedOut {
		return lockfile.Tool{}, fmt.Errorf(
			"%w: %s: this hermetic verifies no evidence yet, and locks a tool only on its digest; "+
				"to accept that for this tool: opt-out.%s = \"<why>\"",
			ErrUnverified, name, manifest.OptOutAuthenticity,
		)
	}

	format := store.Format(entry.Unpack)
	if !format.Known() {
		return lockfile.Tool{}, fmt.Errorf("%w: %s: unpack = %q is not a format hermetic unpacks",
			ErrDescription, name, entry.Unpack)
	}

	exchange := fetch.HybridOnly
	if _, optedOut := entry.OptOut[manifest.OptOutTLSPQ]; optedOut {
		exchange = fetch.ClassicalToo
	}

	resolved := lockfile.Tool{
		Version: entry.Version, Decision: entry.Decision(), Assets: map[platform.Platform]lockfile.Asset{},
	}

	for _, target := range platforms {
		address, provides := entry.Asset(target)
		r.Report(fmt.Sprintf("resolving %s %s (%s)", name, entry.Version, target))

		asset, err := r.asset(ctx, address, format, provides, exchange)
		if err != nil {
			return lockfile.Tool{}, fmt.Errorf("%s %s (%s): %w", name, entry.Version, target, err)
		}

		resolved.Assets[target] = asset
	}

	return resolved, nil
}

// asset fetches one platform's file into the store, unpacks it, and checks that
// every name it should provide is an executable of the tree.
func (r Resolver) asset(
	ctx context.Context,
	address string,
	format store.Format,
	provides map[string]string,
	exchange fetch.KeyExchange,
) (lockfile.Asset, error) {
	file, err := lockfile.FileName(address)
	if err != nil {
		return lockfile.Asset{}, fmt.Errorf("%w: %w", ErrDescription, err)
	}

	content, err := r.Fetch.Get(ctx, address, exchange)
	if err != nil {
		return lockfile.Asset{}, err
	}

	blob, size, err := r.Store.AddBlob(content)

	if closed := content.Close(); err == nil && closed != nil && !errors.Is(closed, io.EOF) {
		err = fmt.Errorf("get %s: %w", address, closed)
	}

	if err != nil {
		return lockfile.Asset{}, err
	}

	tree, err := r.Store.Unpack(blob, format, file)
	if err != nil {
		return lockfile.Asset{}, err
	}

	for _, provided := range slices.Sorted(maps.Keys(provides)) {
		if _, err := r.Store.Executable(tree, provides[provided]); err != nil {
			return lockfile.Asset{}, fmt.Errorf("%w: %s is not at %q in what %s unpacks to: %w",
				ErrDescription, provided, provides[provided], address, err)
		}
	}

	return lockfile.Asset{URL: address, Digest: blob, Size: size, Unpack: format, Tree: tree, Provides: provides}, nil
}
