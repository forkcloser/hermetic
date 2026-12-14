// Package prepare makes a project ready to run on this host: the store holds
// every tool the lock names for the platform, each checked against the lock, and
// one directory holds a link per name the project provides.
//
// It computes nothing about what a tool is: the lock says which file, which
// digest, which tree and which path, and anything that differs is an error.
package prepare

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	xos "github.com/forkcloser/go-xos"

	"github.com/forkcloser/hermetic/internal/digest"
	"github.com/forkcloser/hermetic/internal/fetch"
	"github.com/forkcloser/hermetic/internal/lockfile"
	"github.com/forkcloser/hermetic/internal/manifest"
	"github.com/forkcloser/hermetic/internal/platform"
	"github.com/forkcloser/hermetic/internal/project"
	"github.com/forkcloser/hermetic/internal/root"
	"github.com/forkcloser/hermetic/internal/store"
)

var (
	// ErrPlatform is the error for a project that does not list the platform it
	// is prepared for.
	ErrPlatform = errors.New("the project is not for this platform")
	// ErrConflict is the error for a name two tools provide.
	ErrConflict = errors.New("a name is provided twice")
	// ErrTree is the error for a file that does not unpack to the tree the lock
	// records.
	ErrTree = errors.New("the file does not unpack to what the lock records")
)

// A root is one principal's: nobody else reads it.
const directoryMode = 0o700

// Preparer prepares projects under one root.
type Preparer struct {
	// Root is where what is prepared is kept.
	Root root.Root
	// Store holds the tools.
	Store *store.Store
	// Fetch gets what the store does not hold.
	Fetch *fetch.Client
	// Report is told what is being fetched, one line at a time.
	Report func(line string)
	// Self is the hermetic executable the tools directory provides under
	// hermetic's own name, so that a command run there calls the hermetic that
	// runs it. Empty, the directory provides none.
	Self string
}

// selfName is the name hermetic is run by in a tools directory. No tool provides
// it.
const selfName = "hermetic"

// Tools makes sure the store holds every tool of the project for a platform, and
// returns the directory that holds one link per name those tools provide. The
// directory is named after what it links, so it never changes once it exists.
func (p Preparer) Tools(
	ctx context.Context,
	owner project.Project,
	lock lockfile.Lock,
	target platform.Platform,
) (string, error) {
	if !slices.Contains(owner.Manifest.Platforms, target) {
		return "", fmt.Errorf("%w: %s is not among the manifest's platforms", ErrPlatform, target)
	}

	if err := p.use(owner, lock, target); err != nil {
		return "", err
	}

	links := map[string]string{}
	owners := map[string]string{}

	for _, name := range published(lock, target) {
		asset := lock.Tools[name].Assets[target]

		if err := p.hold(ctx, name, lock.Tools[name].Version, owner.Manifest.Tools[name], asset, target); err != nil {
			return "", err
		}

		if err := p.provide(links, owners, name, asset, owner.Manifest); err != nil {
			return "", err
		}
	}

	if err := p.artifacts(ctx, owner, lock, target); err != nil {
		return "", err
	}

	if p.Self != "" {
		links[selfName] = p.Self
	}

	return p.link(owner, links)
}

// provide adds to links each name a tool provides that is its own, with where
// its program is.
func (p Preparer) provide(
	links, owners map[string]string,
	name string,
	asset lockfile.Asset,
	from manifest.Manifest,
) error {
	for provided, where := range asset.Provides {
		mine, err := claim(owners, provided, name, from)
		if err != nil {
			return err
		}

		if !mine {
			continue
		}

		executable, err := p.Store.Executable(asset.Tree, where)
		if err != nil {
			return fmt.Errorf("%s: %s: %w", name, provided, err)
		}

		links[provided] = executable
	}

	return nil
}

// published is the names of the tools a lock holds for a platform, in order: a
// tool that excludes the platform is not there.
func published(lock lockfile.Lock, target platform.Platform) []string {
	return slices.DeleteFunc(slices.Sorted(maps.Keys(lock.Tools)), func(name string) bool {
		_, held := lock.Tools[name].Assets[target]

		return !held
	})
}

// artifacts makes sure the store holds every artifact of the project: the same
// file on every platform, which provides no name.
func (p Preparer) artifacts(
	ctx context.Context,
	owner project.Project,
	lock lockfile.Lock,
	target platform.Platform,
) error {
	for _, name := range slices.Sorted(maps.Keys(lock.Artifacts)) {
		kept := lock.Artifacts[name]

		if err := p.hold(ctx, name, kept.Version, owner.Manifest.Artifacts[name], kept.Asset, target); err != nil {
			return err
		}
	}

	return nil
}

// claim records that a tool provides a name, which no other may: hermetic's own
// is taken before any tool's.
//
// A name two tools provide is the one's whose entry overrides the include the
// other is from, and nobody's otherwise. Mine is whether the name is the
// tool's.
func claim(owners map[string]string, provided, tool string, from manifest.Manifest) (mine bool, err error) {
	if provided == selfName {
		return false, fmt.Errorf("%w: %s, by %s: the name is hermetic's own", ErrConflict, provided, tool)
	}

	other, taken := owners[provided]

	// An override is of an include: the manifest's own packages, which are from
	// none, override nothing of each other.
	overrides := func(winner, loser string) bool {
		include, included := from.From[loser]

		return included && from.Tools[winner].Overrides == include
	}

	switch {
	case taken && overrides(other, tool):
		return false, nil
	case taken && !overrides(tool, other):
		return false, fmt.Errorf("%w: %s, by %s and by %s", ErrConflict, provided, other, tool)
	}

	owners[provided] = tool

	return true, nil
}

// hold makes sure the store holds the tree of one tool, fetching and unpacking its
// file when it does not.
func (p Preparer) hold(
	ctx context.Context,
	name, version string,
	entry manifest.Tool,
	asset lockfile.Asset,
	target platform.Platform,
) error {
	if _, held, err := p.Store.Tree(asset.Tree); err != nil || held {
		return err
	}

	// Another process may be making this very tree: wait for it, then look again.
	release, refused := p.Store.Reserve(asset.Tree)
	if refused != nil {
		return refused
	}

	defer release()

	if _, held, err := p.Store.Tree(asset.Tree); err != nil || held {
		return err
	}

	if _, held, err := p.Store.Blob(asset.Digest); err != nil {
		return err
	} else if !held {
		p.Report(fmt.Sprintf("fetching %s %s (%s)", name, version, target))

		if err := p.fetch(ctx, entry, asset); err != nil {
			return fmt.Errorf("%s %s (%s): %w", name, version, target, err)
		}
	}

	file, err := lockfile.FileName(asset.URL)
	if err != nil {
		return err
	}

	unpacked, err := p.Store.Unpack(asset.Digest, asset.Unpack, file)
	if err != nil {
		return fmt.Errorf("%s %s (%s): %w", name, version, target, err)
	}

	if unpacked != asset.Tree {
		return fmt.Errorf("%w: %s %s (%s) unpacks to %s, and the lock records %s",
			ErrTree, name, version, target, unpacked, asset.Tree)
	}

	return nil
}

// fetch gets one file into the store, held to the digest and size the lock
// records.
func (p Preparer) fetch(ctx context.Context, entry manifest.Tool, asset lockfile.Asset) error {
	content, err := p.Fetch.Get(ctx, asset.URL, fetch.LevelOf(entry.OptOut))
	if err != nil {
		return err
	}

	_, err = p.Store.PutBlob(content, asset.Digest, asset.Size)

	if closed := content.Close(); err == nil && closed != nil && !errors.Is(closed, io.EOF) {
		return fmt.Errorf("get %s: %w", asset.URL, closed)
	}

	return err
}

// linked is the file name of the link a name is run by. Windows runs a file by
// its extension, so a link there carries its file's.
func linked(name, executable string) string {
	if runtime.GOOS == "windows" && filepath.Ext(name) == "" {
		return name + filepath.Ext(executable)
	}

	return name
}

// link returns the directory holding the links, creating it when it does not
// exist. Its name is the digest of what it links: the same tools always give the
// same directory, and a change of any gives another.
func (p Preparer) link(owner project.Project, links map[string]string) (string, error) {
	var listing strings.Builder

	for _, name := range slices.Sorted(maps.Keys(links)) {
		fmt.Fprintf(&listing, "%s\t%s\n", name, links[name])
	}

	environments := filepath.Join(p.Root.Checkout(owner.Repository, owner.Dir), "env")
	final := filepath.Join(environments, digest.Of([]byte(listing.String())).Hex())
	tools := filepath.Join(final, "bin")

	if _, err := os.Lstat(tools); err == nil {
		return tools, nil
	}

	if err := os.MkdirAll(environments, directoryMode); err != nil {
		return "", fmt.Errorf("prepare the tools: %w", err)
	}

	work, err := xos.MkdirTemp(environments, "tmp-")
	if err != nil {
		return "", fmt.Errorf("prepare the tools: %w", err)
	}

	// Gone once renamed; this removes what a failure leaves.
	defer os.RemoveAll(work) //nolint:errcheck // nothing to report: the directory is nobody's.

	if err := os.Mkdir(filepath.Join(work, "bin"), directoryMode); err != nil {
		return "", fmt.Errorf("prepare the tools: %w", err)
	}

	for name, executable := range links {
		if err := os.Symlink(executable, filepath.Join(work, "bin", linked(name, executable))); err != nil {
			return "", fmt.Errorf("prepare the tools: %w", err)
		}
	}

	// #nosec G302 -- a directory: it is entered by its execute bit.
	if err := os.Chmod(work, directoryMode); err != nil {
		return "", fmt.Errorf("prepare the tools: %w", err)
	}

	// Another process that made the same directory first made the same links.
	if err := xos.Rename(work, final); err != nil {
		if _, exists := os.Lstat(tools); exists != nil {
			return "", fmt.Errorf("prepare the tools: %w", err)
		}
	}

	return tools, nil
}
