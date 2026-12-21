// Package resolve turns what a manifest decides into what a lock records: for each
// tool and each platform, it fetches the file the manifest's entry describes,
// verifies every piece of evidence the entry names against the identity the
// entry names, and records what that file is, what it unpacks to, and where each
// name it provides is in that tree.
//
// A tool is resolved only when its evidence holds, for every platform, or when
// its entry gives authenticity up, by name and with a reason. Resolving never
// makes that decision for the manifest, and a file is unpacked only once it is
// authenticated.
package resolve

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/forkcloser/hermetic/internal/digest"
	"github.com/forkcloser/hermetic/internal/fetch"
	"github.com/forkcloser/hermetic/internal/github"
	"github.com/forkcloser/hermetic/internal/lockfile"
	"github.com/forkcloser/hermetic/internal/manifest"
	"github.com/forkcloser/hermetic/internal/platform"
	"github.com/forkcloser/hermetic/internal/store"
	"github.com/forkcloser/hermetic/internal/verify"
)

var (
	// ErrUnverified is the error for a tool nothing authenticates: its entry
	// names no evidence and does not give authenticity up, or the evidence it
	// names does not hold.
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
	// GitHub is asked for the attestations it holds.
	GitHub github.Client
	// Verify verifies the evidence.
	Verify *verify.Verifier
	// Report is told what is being fetched, one line at a time.
	Report func(line string)
	// Now is the time a release's age is counted to; the clock's when nil.
	Now func() time.Time
}

// Lock returns the lock for a manifest. A tool that previous already resolves for
// what the manifest decides today is kept as it is; the others are resolved, for
// every platform of the manifest. A tool the manifest no longer has is dropped.
//
// A version other than the one locked is resolved only when it is past the
// cooldown and not older, or when allowed says the decision was made:
// otherwise the error is [ErrFreshness], and names the command that makes it.
func (r Resolver) Lock(
	ctx context.Context,
	from manifest.Manifest,
	previous lockfile.Lock,
	allowed Allowed,
) (lockfile.Lock, error) {
	lock := lockfile.Lock{Tools: map[string]lockfile.Tool{}, Artifacts: map[string]lockfile.Artifact{}}

	// Every decision before any file: a lock that needs three is told of the
	// three, and fetches nothing for the first.
	if err := r.decisions(ctx, from, previous, allowed); err != nil {
		return lockfile.Lock{}, err
	}

	for _, name := range slices.Sorted(maps.Keys(from.Tools)) {
		entry := from.Tools[name]

		if kept, current := keep(previous.Tools[name], entry, entry.For(from.Platforms)); current {
			lock.Tools[name] = kept

			continue
		}

		resolved, err := r.tool(ctx, name, entry, entry.For(from.Platforms))
		if err != nil {
			return lockfile.Lock{}, err
		}

		lock.Tools[name] = resolved
	}

	for _, name := range slices.Sorted(maps.Keys(from.Artifacts)) {
		entry := from.Artifacts[name]

		if kept, current := previous.Artifacts[name]; current && kept.Resolves(entry) {
			lock.Artifacts[name] = kept

			continue
		}

		resolved, err := r.artifact(ctx, name, entry)
		if err != nil {
			return lockfile.Lock{}, err
		}

		lock.Artifacts[name] = resolved
	}

	return lock, nil
}

// unresolved is a package the lock to write does not keep from the one before.
type unresolved struct {
	table, name string
	entry       manifest.Tool
	// locked is what the lock before held of it: its version, at least.
	locked lockfile.Tool
}

// pending is the packages a lock resolves: those the lock before does not hold
// as the manifest decides them today, tools then artifacts, each in order.
func pending(from manifest.Manifest, previous lockfile.Lock) []unresolved {
	var found []unresolved

	for _, name := range slices.Sorted(maps.Keys(from.Tools)) {
		entry := from.Tools[name]
		if _, current := keep(previous.Tools[name], entry, entry.For(from.Platforms)); !current {
			found = append(found, unresolved{"tools", name, entry, previous.Tools[name]})
		}
	}

	for _, name := range slices.Sorted(maps.Keys(from.Artifacts)) {
		entry := from.Artifacts[name]
		if kept, current := previous.Artifacts[name]; !current || !kept.Resolves(entry) {
			found = append(found, unresolved{"artifacts", name, entry, lockfile.Tool{Version: kept.Version}})
		}
	}

	return found
}

// decisions refuses a lock that needs a decision nobody made, for any package
// it would resolve. Versions that wait for one are refused together, since the
// command that takes one locks the project, and is refused for the next.
func (r Resolver) decisions(
	ctx context.Context,
	from manifest.Manifest,
	previous lockfile.Lock,
	allowed Allowed,
) error {
	var (
		waiting []string
		asked   []string
		first   error
	)

	for _, each := range pending(from, previous) {
		err := r.decided(ctx, each.table, each.name, each.entry, each.locked, from, allowed)

		switch {
		case err == nil:
			continue
		case !errors.Is(err, ErrFreshness):
			return err
		case first == nil:
			first = err
		}

		waiting = append(waiting, strings.TrimPrefix(err.Error(), ErrFreshness.Error()+": "))
		asked = append(asked, each.name+"@"+each.entry.Version)
	}

	// One refusal is said as it is.
	if len(waiting) <= 1 {
		return first
	}

	return fmt.Errorf("%w: %d versions wait for one: %s; update takes several at once: hermetic update %s",
		ErrFreshness, len(waiting), strings.Join(waiting, "; "), strings.Join(asked, " "))
}

// artifact fetches an artifact's file into the store, authenticates it and
// makes its tree.
func (r Resolver) artifact(ctx context.Context, name string, entry manifest.Tool) (lockfile.Artifact, error) {
	r.Report(strings.TrimSpace(fmt.Sprintf("resolving %s %s", name, entry.Version)))

	// An artifact is described for no platform: its description holds nothing
	// a platform replaces.
	asset, provenance, err := r.asset(ctx, entry, platform.Platform{}, exchange(entry))
	if err != nil {
		return lockfile.Artifact{}, fmt.Errorf("%s: %w", name, err)
	}

	return lockfile.Artifact{
		Version: entry.Version, Decision: entry.Decision(), Evidence: entry.Evidence(),
		Provenance: len(entry.Evidence()) > 0 && provenance, Asset: asset,
	}, nil
}

// mostExecutables is how many of a tree's executables an error names.
const mostExecutables = 20

// executables says which files of a tree made for a system run there, for the
// error of an entry that names another.
func (r Resolver) executables(tree digest.Digest, system string) string {
	found, err := r.Store.Programs(tree, system)

	switch {
	case err != nil || len(found) == 0:
		return "it holds no executable file"
	case len(found) > mostExecutables:
		return fmt.Sprintf("its executable files, the first %d of %d: %s",
			mostExecutables, len(found), strings.Join(found[:mostExecutables], ", "))
	default:
		return "its executable files: " + strings.Join(found, ", ")
	}
}

// keep returns what was locked for a tool, for the manifest's platforms alone,
// and whether it is still what the entry decides.
func keep(locked lockfile.Tool, entry manifest.Tool, platforms []platform.Platform) (lockfile.Tool, bool) {
	if !locked.Resolves(entry, platforms) {
		return lockfile.Tool{}, false
	}

	kept := lockfile.Tool{
		Version:    locked.Version,
		Decision:   locked.Decision,
		Evidence:   locked.Evidence,
		Provenance: locked.Provenance,
		Assets:     map[platform.Platform]lockfile.Asset{},
	}

	for _, target := range platforms {
		kept.Assets[target] = locked.Assets[target]
	}

	return kept, true
}

// decided refuses a tool before anything of it is fetched: one whose entry
// leaves authenticity undecided, or whose version needs a decision.
func (r Resolver) decided(
	ctx context.Context,
	table, name string,
	entry manifest.Tool,
	locked lockfile.Tool,
	from manifest.Manifest,
	allowed Allowed,
) error {
	if _, optedOut := entry.OptOut[manifest.OptOutAuthenticity]; !optedOut && len(entry.Evidence()) == 0 {
		return fmt.Errorf(
			"%w: %s names no evidence that its publisher released it; "+
				"name it under [%s.%s.authenticity], or accept it on its digest alone: "+
				"opt-out.%s = \"<why>\"",
			ErrUnverified, name, table, name, manifest.OptOutAuthenticity,
		)
	}

	return r.fresh(ctx, name, entry, locked, from.CooldownOf(r.Origin(entry)), allowed)
}

func (r Resolver) tool(
	ctx context.Context,
	name string,
	entry manifest.Tool,
	platforms []platform.Platform,
) (lockfile.Tool, error) {
	exchange := exchange(entry)

	resolved := lockfile.Tool{
		Version: entry.Version, Decision: entry.Decision(), Evidence: entry.Evidence(),
		Provenance: len(entry.Evidence()) > 0, Assets: map[platform.Platform]lockfile.Asset{},
	}

	for _, target := range platforms {
		r.Report(fmt.Sprintf("resolving %s %s (%s)", name, entry.Version, target))

		asset, provenance, err := r.asset(ctx, entry, target, exchange)
		if err != nil {
			return lockfile.Tool{}, fmt.Errorf("%s %s (%s): %w", name, entry.Version, target, err)
		}

		resolved.Assets[target] = asset
		resolved.Provenance = resolved.Provenance && provenance
	}

	return resolved, nil
}

// asset fetches one platform's file into the store, authenticates it, unpacks
// it, and checks that every name it should provide is an executable of the tree.
// It also reports whether the evidence says how the file was built.
func (r Resolver) asset(
	ctx context.Context,
	entry manifest.Tool,
	target platform.Platform,
	exchange fetch.Level,
) (lockfile.Asset, bool, error) {
	entry, err := r.found(ctx, entry, target, exchange)
	if err != nil {
		return lockfile.Asset{}, false, err
	}

	described := entry.Asset(target)
	address, provides := described.URL, described.Provides

	format := store.Format(described.Unpack)
	if !format.Known() {
		return lockfile.Asset{}, false, fmt.Errorf("%w: unpack = %q is not a format hermetic unpacks",
			ErrDescription, described.Unpack)
	}

	file, err := lockfile.FileName(address)
	if err != nil {
		return lockfile.Asset{}, false, fmt.Errorf("%w: %w", ErrDescription, err)
	}

	content, err := r.Fetch.Get(ctx, address, exchange)
	if err != nil {
		return lockfile.Asset{}, false, err
	}

	blob, size, err := r.Store.AddBlob(ctx, content)

	if closed := content.Close(); err == nil && closed != nil && !errors.Is(closed, io.EOF) {
		err = fmt.Errorf("get %s: %w", address, closed)
	}

	if err != nil {
		return lockfile.Asset{}, false, err
	}

	provenance, err := r.authenticate(ctx, entry, target, file, blob, exchange)
	if err != nil {
		return lockfile.Asset{}, false, err
	}

	tree, err := r.Store.Unpack(ctx, blob, format, file, entry.OutsideLinks...)
	if err != nil {
		return lockfile.Asset{}, false, err
	}

	for _, provided := range slices.Sorted(maps.Keys(provides)) {
		if _, err := r.Store.Runnable(tree, provides[provided], target.OS()); err != nil {
			return lockfile.Asset{}, false, fmt.Errorf("%w: %s is not at %q in what %s unpacks to (%s): %w",
				ErrDescription, provided, provides[provided], address, r.executables(tree, target.OS()), err)
		}
	}

	return lockfile.Asset{
		URL: address, Digest: blob, Size: size, Unpack: format, Tree: tree, Provides: provides,
		OutsideLinks: entry.OutsideLinks,
	}, provenance, nil
}
