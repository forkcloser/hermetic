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
	"net/url"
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
	// ErrReplaced is the error for a file that is not the one locked for the
	// same version, whatever address serves it; for a package with no
	// version, the one locked at the same address.
	ErrReplaced = errors.New("the file is not the one locked")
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
// A package resolved again at the version locked, because its entry describes
// it otherwise, is the file locked or [ErrReplaced], unless allowed says the
// file served now is taken.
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

		kept, current := keep(previous.Tools[name], entry, entry.For(from.Platforms))
		if current && !allowed.Replaced[name] {
			lock.Tools[name] = kept

			continue
		}

		resolved, err := r.tool(ctx, name, entry, entry.For(from.Platforms))
		if err != nil {
			return lockfile.Lock{}, err
		}

		for target, asset := range resolved.Assets {
			locked := previous.Tools[name]
			if err = allowed.same(name, entry.Version, locked.Version, locked.Assets[target], asset); err != nil {
				return lockfile.Lock{}, err
			}
		}

		lock.Tools[name] = resolved
	}

	if err := r.artifacts(ctx, from, previous, allowed, lock.Artifacts); err != nil {
		return lockfile.Lock{}, err
	}

	return lock, nil
}

// artifacts resolves into locked the artifacts the lock before does not hold as
// the manifest decides them today, and keeps the others.
func (r Resolver) artifacts(
	ctx context.Context,
	from manifest.Manifest,
	previous lockfile.Lock,
	allowed Allowed,
	locked map[string]lockfile.Artifact,
) error {
	for _, name := range slices.Sorted(maps.Keys(from.Artifacts)) {
		entry := from.Artifacts[name]

		kept, current := previous.Artifacts[name]
		if current && kept.Resolves(entry) && !allowed.Replaced[name] {
			locked[name] = kept

			continue
		}

		resolved, err := r.artifact(ctx, name, entry)
		if err != nil {
			return err
		}

		if err = allowed.same(name, entry.Version, kept.Version, kept.Asset, resolved.Asset); err != nil {
			return err
		}

		locked[name] = resolved
	}

	return nil
}

// same refuses a file resolved for the version the lock before held that is
// not the file it held for the platform: an entry described otherwise is
// resolved again, and a publisher that serves another file since is not taken
// at its word, unless the package was named to take it. The address is no part
// of it: other bytes under another name of the release, or from another
// source, are as much another file.
//
// A package with no version is the file at its address, and nothing else says
// what was locked: at another address it is another file by its entry's own
// words, which no command takes for it.
func (a Allowed) same(name, version, lockedVersion string, locked, resolved lockfile.Asset) error {
	// A platform the lock before held no file for has none to be held to.
	if a.Replaced[name] || lockedVersion != version || locked.Digest.IsZero() || locked.Digest == resolved.Digest ||
		(version == "" && locked.URL != resolved.URL) {
		return nil
	}

	// With no version the address is the same one, and the package is named
	// alone: it has no version to be named with.
	if version == "" {
		return fmt.Errorf("%w: %s: %s serves %s, and %s is locked; to take the file it serves now: "+
			"hermetic update --allow-replaced %s",
			ErrReplaced, name, resolved.URL, resolved.Digest, locked.Digest, name)
	}

	served := fmt.Sprintf(
		"%s serves %s, and %s is locked for that version",
		resolved.URL,
		resolved.Digest,
		locked.Digest,
	)
	if locked.URL != resolved.URL {
		served = fmt.Sprintf("%s is %s, and the file locked for that version is %s from %s",
			resolved.URL, resolved.Digest, locked.Digest, locked.URL)
	}

	return fmt.Errorf("%w: %s %s: %s; to take the file it serves now: hermetic update --allow-replaced %s@%s",
		ErrReplaced, name, version, served, name, version)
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
	asset, provenance, err := r.asset(ctx, entry, platform.Platform{})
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

	// Before the release is asked for by the name the entry gives it.
	if err := r.named(entry); err != nil {
		return fmt.Errorf("%s %s: %w", name, entry.Version, err)
	}

	return r.fresh(ctx, name, entry, locked, from.CooldownOf(r.Origin(entry)), allowed)
}

func (r Resolver) tool(
	ctx context.Context,
	name string,
	entry manifest.Tool,
	platforms []platform.Platform,
) (lockfile.Tool, error) {
	resolved := lockfile.Tool{
		Version: entry.Version, Decision: entry.Decision(), Evidence: entry.Evidence(),
		Provenance: len(entry.Evidence()) > 0, Assets: map[platform.Platform]lockfile.Asset{},
	}

	for _, target := range platforms {
		r.Report(fmt.Sprintf("resolving %s %s (%s)", name, entry.Version, target))

		asset, provenance, err := r.asset(ctx, entry, target)
		if err != nil {
			return lockfile.Tool{}, fmt.Errorf("%s %s (%s): %w", name, entry.Version, target, err)
		}

		resolved.Assets[target] = asset
		resolved.Provenance = resolved.Provenance && provenance
	}

	return resolved, nil
}

// runs refuses a program that was built for another system or architecture
// than the platform's. One built for another architecture of the platform's
// system is taken when the entry gives emulation up for that platform. A file
// that is no program of a system (a script) says nothing of where it runs, and
// is taken.
func (r Resolver) runs(
	entry manifest.Tool,
	target platform.Platform,
	tree digest.Digest,
	name, file string,
) error {
	built, native, err := r.Store.Built(tree, file)
	if err != nil {
		return err
	}

	if !native || built.For(target.OS(), target.Arch()) {
		return nil
	}

	if built.OS != target.OS() {
		return fmt.Errorf("%w: %s, at %q, is a program built for %s, and %s runs one built for %s/%s",
			ErrDescription, name, file, built, target, target.OS(), target.Arch())
	}

	if entry.Emulates(target) {
		return nil
	}

	return fmt.Errorf("%w: %s, at %q, is a program built for %s, and %s runs one built for %s/%s; a platform that"+
		" runs it under emulation says so, in the platform's table of the entry (platform.%q):"+
		" opt-out.%s = \"<why>\", which add writes for --opt-out %s@%s=\"<why>\"",
		ErrDescription, name, file, built, target, target.OS(), target.Arch(), target.String(),
		manifest.OptOutEmulation, manifest.OptOutEmulation, target)
}

// named refuses an entry whose file is in a release of GitHub that is not
// the one the entry names. Its later versions are GitHub's releases, each read
// by the tag the entry writes: with a tag written in the source alone, the
// entry locks, and no later version is ever found under the name it asks by.
// A tag no entry can say is left to the source, as add leaves it.
//
// A source a platform writes in its place is held to the release the entry's
// own is in, when it is a file of the same repository: the entry says one
// version for every platform, and update moves that version and no platform's
// source. A file of another repository is left to its source: nothing says how
// that repository names its releases.
func (r Resolver) named(entry manifest.Tool) error {
	// The source as it is written for every platform.
	address := entry.Asset(platform.Platform{}).URL

	repo, onGitHub := r.GitHub.Source(address)
	if !onGitHub {
		return nil
	}

	// Its versions are tags read elsewhere: nothing holds the entry to a name
	// for its release, and its platforms are held to the release of its file
	// all the same.
	if entry.Versions.GitHubTags != "" {
		return r.oneRelease(entry, repo)
	}

	// The release as the address says it, before anything is read of how it
	// writes the version: tagAt answers the version for a tag the version is
	// not in once ("nightly", "v1.1" for 1), and for one written escaped.
	release := releaseAt(address)
	if release == entry.Release() {
		return r.oneRelease(entry, repo)
	}

	tag := r.tagAt(address, entry.Version)

	switch {
	case tag == entry.Release():
		return r.oneRelease(entry, repo)
	case entry.Tag == "":
		return fmt.Errorf("%w: its file is in the release %s of %s, and the entry says no tag, so that its "+
			"release is %s: say the tag, tag = %q, and write {tag} where the source writes it",
			ErrDescription, tag, repo, entry.Version, tagLine(tag, entry.Version))
	default:
		return fmt.Errorf("%w: the entry's tag names its release %s, and its source is a file of the release %s of %s",
			ErrDescription, entry.Release(), release, repo)
	}
}

// oneRelease refuses an entry with a platform whose own source is a file of
// another release of the entry's repository than the entry's source is.
func (r Resolver) oneRelease(entry manifest.Tool, repo string) error {
	// The entry as it is for a platform that writes nothing in its place.
	plain := entry
	plain.Platform = nil

	targets := slices.SortedFunc(maps.Keys(entry.Platform), func(one, other platform.Platform) int {
		return strings.Compare(one.String(), other.String())
	})

	for _, target := range targets {
		if entry.Platform[target].Source == "" {
			continue
		}

		own := entry.Asset(target).URL
		// GitHub reads an owner and a repository whatever their case.
		if of, _ := r.GitHub.Source(own); !strings.EqualFold(of, repo) {
			continue
		}

		if is, of := releaseAt(plain.Asset(target).URL), releaseAt(own); is != of {
			return fmt.Errorf("%w: the entry's source is a file of the release %s of %s, and its source for %s is a "+
				"file of the release %s: a platform kept at another version is an entry of its own, which excludes "+
				"the others", ErrDescription, is, repo, target, of)
		}
	}

	return nil
}

// releaseAt is the release that the file at an address of GitHub's is of, as
// GitHub names it: what the address writes escaped is read as it stands for.
func releaseAt(address string) string {
	_, rest, _ := strings.Cut(address, "/releases/download/")

	// A tag may hold a slash, and a file's name holds none.
	release := rest[:max(strings.LastIndex(rest, "/"), 0)]
	if plain, err := url.PathUnescape(release); err == nil {
		return plain
	}

	return release
}

// asset fetches one platform's file into the store, authenticates it, unpacks
// it, and checks that every name it should provide is an executable of the tree.
// It also reports whether the evidence says how the file was built.
func (r Resolver) asset(
	ctx context.Context,
	entry manifest.Tool,
	target platform.Platform,
) (lockfile.Asset, bool, error) {
	entry, err := r.found(ctx, entry, target)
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

	content, err := r.Fetch.Get(ctx, address)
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

	provenance, err := r.authenticate(ctx, entry, target, file, blob)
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

		if err := r.runs(entry, target, tree, provided, provides[provided]); err != nil {
			return lockfile.Asset{}, false, fmt.Errorf("%w, in what %s unpacks to", err, address)
		}
	}

	return lockfile.Asset{
		URL: address, Digest: blob, Size: size, Unpack: format, Provides: provides,
		OutsideLinks: entry.OutsideLinks,
	}, provenance, nil
}
