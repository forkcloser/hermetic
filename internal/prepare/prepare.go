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
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync/atomic"

	filesystem "go.farcloser.world/filesystem"
	xos "go.farcloser.world/xos"

	"github.com/forkcloser/hermetic/internal/digest"
	"github.com/forkcloser/hermetic/internal/fetch"
	"github.com/forkcloser/hermetic/internal/index"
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
	// ErrSystem is the error for a program of the host the project runs by
	// name, which the host does not have where the manifest says.
	ErrSystem = errors.New("no such program on this host")
	// ErrLauncher is the error for a name that has to be the launcher's, with no
	// launcher to make it of.
	ErrLauncher = errors.New("the launcher that ships beside hermetic is not there")
	// ErrEnvironment is the error for a tools directory that is not one
	// hermetic made, or whose record cannot be relied on.
	ErrEnvironment = errors.New("not a tools directory of hermetic")
	// ErrTree is the error for a file that does not unpack to the tree the lock
	// records.
	ErrTree = errors.New("the file does not unpack to what the lock records")
)

// A root is one principal's: nobody else reads it.
const (
	directoryMode  = 0o700
	executableMode = 0o700
	recordMode     = 0o600
)

const (
	binName      = "bin"
	launcherName = "launch"
	windows      = "windows"
)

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
	// Launcher is the launcher that ships beside hermetic: what a name is made
	// of when it cannot be a link to its tool. Empty, there is none: every tool
	// is then held before its name is made, and nothing is prepared on Windows.
	Launcher string
}

// selfName is the name hermetic is run by in a tools directory. No tool provides
// it.
const selfName = manifest.SelfName

// Tools makes sure the store holds every tool of the project for a platform, and
// returns the directory that holds one name per name those tools provide. The
// directory is named after what its names run, so what it means never changes
// once it exists.
func (p Preparer) Tools(
	ctx context.Context,
	owner project.Project,
	lock lockfile.Lock,
	target platform.Platform,
) (string, error) {
	return p.settling(owner.Manifest.GivenUp()).prepare(ctx, owner, lock, target, func(string) bool { return true })
}

// Environment is [Preparer.Tools] for a command about to run: the store is made
// to hold the tools named, the artifacts, and nothing else it does not hold
// already. A name whose tool is not held is the launcher's, which has hermetic
// fetch it when the name is first called. With no launcher, every tool is held.
// On Windows too: a program of the MSYS runtime that calls a name reaches the
// launcher with its arguments rewritten, and only a tool that is held has the
// link such a program follows instead.
func (p Preparer) Environment(
	ctx context.Context,
	owner project.Project,
	lock lockfile.Lock,
	target platform.Platform,
	needed []string,
) (string, error) {
	if p.Launcher == "" || runtime.GOOS == windows {
		return p.Tools(ctx, owner, lock, target)
	}

	return p.settling(owner.Manifest.GivenUp()).
		prepare(ctx, owner, lock, target, func(name string) bool { return slices.Contains(needed, name) })
}

// Held makes sure the store holds the tool a name of a tools directory is of,
// and returns the file the name runs. The directory is one [Preparer.Tools]
// made: what it records of the tool is all that is read, and the file fetched
// is held to it.
func (p Preparer) Held(ctx context.Context, tools, name string) (string, error) {
	dir := filepath.Dir(tools)

	content, err := xos.ReadFile(filepath.Join(dir, index.ToolsFile)) // #nosec G304 -- a record hermetic wrote.
	if err != nil {
		return "", fmt.Errorf("%w: %w", ErrEnvironment, err)
	}

	// The directory is named after its record: one that changed is not it.
	if digest.Of(content).Hex() != filepath.Base(dir) {
		return "", fmt.Errorf("%w: %s is not the record %s is named after", ErrEnvironment, index.ToolsFile, dir)
	}

	record, err := index.ReadTools(filepath.Join(dir, index.ToolsFile))
	if err != nil {
		return "", fmt.Errorf("%w: %w", ErrEnvironment, err)
	}

	named, known := record.Names[name]
	if !known {
		return "", fmt.Errorf("%w: %s is not a name of %s", ErrEnvironment, name, dir)
	}

	if named.Package == "" {
		return named.File, nil
	}

	described := record.Packages[named.Package]

	blob, err := digest.Parse(described.Digest)
	if err != nil {
		return "", fmt.Errorf("%w: %s: %w", ErrEnvironment, named.Package, err)
	}

	tree, err := digest.Parse(described.Tree)
	if err != nil {
		return "", fmt.Errorf("%w: %s: %w", ErrEnvironment, named.Package, err)
	}

	host, err := platform.Host()
	if err != nil {
		return "", err
	}

	asset := lockfile.Asset{
		URL: described.URL, Digest: blob, Size: described.Size, Unpack: store.Format(described.Unpack), Tree: tree,
		OutsideLinks: described.OutsideLinks,
	}

	if err = p.settling(record.GivesUp).hold(ctx, named.Package, described.Version, asset, host); err != nil {
		return "", err
	}

	file, err := p.Store.Executable(tree, named.Path)
	if err != nil {
		return "", fmt.Errorf("%s: %s: %w", named.Package, name, err)
	}

	return file, p.settle(dir, record)
}

// settling is the preparer that holds each host to what is given up with it,
// and every other host to the hybrid key exchange.
func (p Preparer) settling(givenUp map[string]string) Preparer {
	settled := p
	settled.Fetch = p.Fetch.For(fetch.LevelsOf(givenUp))

	return settled
}

func (p Preparer) prepare(
	ctx context.Context,
	owner project.Project,
	lock lockfile.Lock,
	target platform.Platform,
	held func(name string) bool,
) (string, error) {
	if !slices.Contains(owner.Manifest.Platforms, target) {
		return "", fmt.Errorf("%w: %s is not among the manifest's platforms", ErrPlatform, target)
	}

	if err := p.use(owner, lock, target); err != nil {
		return "", err
	}

	record := index.Tools{Hermetic: p.Self, Names: map[string]index.Name{}, Packages: map[string]index.Package{}}

	if len(owner.Manifest.Hosts) > 0 {
		record.GivesUp = owner.Manifest.GivenUp()
	}

	owners := map[string]string{}

	for _, name := range published(lock, target) {
		asset := lock.Tools[name].Assets[target]

		if held(name) {
			err := p.hold(ctx, name, lock.Tools[name].Version, asset, target)
			if err != nil {
				return "", err
			}
		}

		if err := p.provide(record, owners, name, asset, owner.Manifest); err != nil {
			return "", err
		}

		record.Packages[name] = described(lock.Tools[name].Version, asset)
	}

	programs, optional := owner.Manifest.System[target.OS()], owner.Manifest.Optional[target.OS()]
	if err := system(record, owners, programs, optional, target); err != nil {
		return "", err
	}

	if err := p.artifacts(ctx, lock, target); err != nil {
		return "", err
	}

	if p.Self != "" {
		record.Names[selfName] = index.Name{File: p.Self}
	}

	if err := distinct(record); err != nil {
		return "", err
	}

	return p.link(record)
}

// system adds to a record each program of the host the project runs by name.
// One a tool provides the name of, and one the host does not have, are refused:
// the first would hide a tool, and the second would be found missing by
// whatever called it. One the manifest says a host may lack is, where it is
// not there, no name of the record: it is the manifest's word that what calls
// it is not run on such a host.
func system(
	record index.Tools,
	owners, programs map[string]string,
	optional map[string]bool,
	target platform.Platform,
) error {
	for _, name := range slices.Sorted(maps.Keys(programs)) {
		where := "system." + target.OS() + "." + name

		if tool, taken := owners[name]; taken {
			return fmt.Errorf("%w: %s, by %s and by %s", ErrConflict, name, tool, where)
		}

		info, err := os.Stat(programs[name])

		switch {
		case errors.Is(err, fs.ErrNotExist) && optional[name]:
			continue
		case err != nil:
			return fmt.Errorf("%w: %s: %w", ErrSystem, where, err)
		case !info.Mode().IsRegular():
			return fmt.Errorf("%w: %s: %s is not a file", ErrSystem, where, programs[name])
		}

		record.Names[name] = index.Name{File: programs[name]}
	}

	return nil
}

// distinct refuses two names of a record that differ by case alone: they are
// one file where the volume ignores case, and one name would run the other's
// tool. On every system, since a name is matched without regard to case on
// every one ([index.Called]).
func distinct(record index.Tools) error {
	spelled := map[string]string{}

	for _, name := range slices.Sorted(maps.Keys(record.Names)) {
		folded := strings.ToLower(name)

		if other, taken := spelled[folded]; taken {
			return fmt.Errorf("%w: %s and %s differ by case alone, and are one name", ErrConflict, other, name)
		}

		spelled[folded] = name
	}

	return nil
}

// described is a package as a tools directory records it.
func described(version string, asset lockfile.Asset) index.Package {
	return index.Package{
		Version: version, URL: asset.URL, Digest: asset.Digest.String(), Size: asset.Size,
		Unpack: string(asset.Unpack), Tree: asset.Tree.String(), OutsideLinks: asset.OutsideLinks,
	}
}

// provide adds to a record each name a tool provides that is its own, with where
// its program is, or will be once the store holds the tool.
func (p Preparer) provide(
	record index.Tools,
	owners map[string]string,
	name string,
	asset lockfile.Asset,
	from manifest.Manifest,
) error {
	_, present, err := p.Store.Tree(asset.Tree)
	if err != nil {
		return err
	}

	for provided, where := range asset.Provides {
		mine, err := claim(owners, provided, name, from)
		if err != nil {
			return err
		}

		if !mine {
			continue
		}

		executable, err := p.Store.Where(asset.Tree, where)

		// What is there is looked at now; what is not, when it is fetched.
		if err == nil && present {
			executable, err = p.Store.Executable(asset.Tree, where)
		}

		if err != nil {
			return fmt.Errorf("%s: %s: %w", name, provided, err)
		}

		record.Names[provided] = index.Name{File: executable, Package: name, Path: where}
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
func (p Preparer) artifacts(ctx context.Context, lock lockfile.Lock, target platform.Platform) error {
	for _, name := range slices.Sorted(maps.Keys(lock.Artifacts)) {
		kept := lock.Artifacts[name]

		if err := p.hold(ctx, name, kept.Version, kept.Asset, target); err != nil {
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
	asset lockfile.Asset,
	target platform.Platform,
) error {
	if _, held, err := p.Store.Tree(asset.Tree); err != nil || held {
		return err
	}

	// Another process may be making this very tree: wait for it, then look again.
	release, refused := p.Store.Reserve(ctx, asset.Tree)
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

		if err := p.fetch(ctx, asset); err != nil {
			return fmt.Errorf("%s %s (%s): %w", name, version, target, err)
		}
	}

	file, err := lockfile.FileName(asset.URL)
	if err != nil {
		return err
	}

	unpacked, err := p.Store.Unpack(ctx, asset.Digest, asset.Unpack, file, asset.OutsideLinks...)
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
func (p Preparer) fetch(ctx context.Context, asset lockfile.Asset) error {
	content, err := p.Fetch.Get(ctx, asset.URL)
	if err != nil {
		return err
	}

	_, err = p.Store.PutBlob(ctx, content, asset.Digest, asset.Size)

	if closed := content.Close(); err == nil && closed != nil && !errors.Is(closed, io.EOF) {
		return fmt.Errorf("get %s: %w", asset.URL, closed)
	}

	return err
}

// link returns the directory holding the names of a record, making it when it
// does not exist. It is named after the digest of the record: the same tools
// always give the same directory, and a change of any gives another. Every
// working tree with that record has this one directory, so nothing decides what
// a name does there but the record and the store: anything else would be one
// project's word, held for another.
func (p Preparer) link(record index.Tools) (string, error) {
	if p.Launcher != "" {
		launcher, read := xos.ReadFile(p.Launcher) // #nosec G304 -- the launcher that ships beside hermetic.
		if read != nil {
			return "", fmt.Errorf("prepare the tools: the launcher: %w", read)
		}

		record.Launcher = digest.Of(launcher).String()
	}

	content, err := record.Encode()
	if err != nil {
		return "", fmt.Errorf("prepare the tools: %w", err)
	}

	environments := p.Root.Environments()
	final := filepath.Join(environments, digest.Of(content).Hex())
	tools := filepath.Join(final, binName)

	if _, missing := os.Lstat(tools); missing == nil {
		return tools, p.settle(final, record)
	}

	if err = os.MkdirAll(environments, directoryMode); err != nil {
		return "", fmt.Errorf("prepare the tools: %w", err)
	}

	work, err := os.MkdirTemp(environments, "tmp-")
	if err != nil {
		return "", fmt.Errorf("prepare the tools: %w", err)
	}

	// Gone once renamed; this removes what a failure leaves.
	defer os.RemoveAll(work) //nolint:errcheck // nothing to report: the directory is nobody's.

	if err := os.Mkdir(filepath.Join(work, binName), directoryMode); err != nil {
		return "", fmt.Errorf("prepare the tools: %w", err)
	}

	if err := filesystem.WriteFile(filepath.Join(work, index.ToolsFile), content, recordMode); err != nil {
		return "", fmt.Errorf("prepare the tools: %w", err)
	}

	if err := p.settle(work, record); err != nil {
		return "", err
	}

	// #nosec G302 -- a directory: it is entered by its execute bit.
	if err := os.Chmod(work, directoryMode); err != nil {
		return "", fmt.Errorf("prepare the tools: %w", err)
	}

	// Another process that made the same directory first made the same names.
	if err := xos.Rename(work, final); err != nil {
		if _, exists := os.Lstat(tools); exists != nil {
			return "", fmt.Errorf("prepare the tools: %w", err)
		}
	}

	return tools, nil
}

// settle makes each name of a tools directory what the store allows now: a
// link to its file when the store holds it, and the launcher otherwise, so that
// a name is never one that leads nowhere and lets the next directory of PATH
// answer for it. On Windows every name is the launcher: a program reached
// through a link there loses the libraries beside its file, and making the link
// takes a privilege. A name the store holds has there, beside the launcher,
// the link a program of the MSYS runtime follows instead ([beside]).
func (p Preparer) settle(dir string, record index.Tools) error {
	for _, name := range slices.Sorted(maps.Keys(record.Names)) {
		entry := filepath.Join(dir, binName, name+exe())

		_, absent := os.Stat(record.Names[name].File)
		held := absent == nil
		direct := held && runtime.GOOS != windows

		missing, linked := true, false

		if info, err := os.Lstat(entry); err == nil {
			missing, linked = false, info.Mode()&fs.ModeSymlink != 0
		}

		var err error

		switch {
		case direct && !linked:
			err = replace(dir, entry, func(aside string) error { return os.Symlink(record.Names[name].File, aside) })
		case !direct && (missing || linked):
			err = p.launched(dir, entry)
		}

		if err == nil && runtime.GOOS == windows {
			err = beside(dir, name, record.Names[name].File, held)
		}

		if err != nil {
			return fmt.Errorf("prepare the tools: %s: %w", name, err)
		}
	}

	return nil
}

// launched makes a name of a tools directory the launcher: a hard link to the
// one copy the directory keeps, and a copy of its own where the volume has no
// hard link.
func (p Preparer) launched(dir, entry string) error {
	if p.Launcher == "" {
		return ErrLauncher
	}

	kept := filepath.Join(dir, launcherName+exe())

	if _, err := os.Lstat(kept); err != nil {
		content, err := xos.ReadFile(p.Launcher) // #nosec G304 -- the launcher that ships beside hermetic.
		if err != nil {
			return fmt.Errorf("the launcher: %w", err)
		}

		if err := filesystem.WriteFile(kept, content, executableMode); err != nil {
			return fmt.Errorf("the launcher: %w", err)
		}
	}

	return replace(dir, entry, func(aside string) error {
		if os.Link(kept, aside) == nil {
			return nil
		}

		content, err := xos.ReadFile(kept) // #nosec G304 -- the launcher this directory keeps.
		if err != nil {
			return err //nolint:wrapcheck // the caller names the name.
		}

		return filesystem.WriteFile(aside, content, executableMode)
	})
}

// asides numbers what this process makes aside, so that no two are one file.
//
//nolint:gochecknoglobals // a counter, with no other state.
var asides atomic.Uint64

// replace makes a name of a tools directory anew, aside, and renames it into
// place: a name is never missing while it changes, and two processes that
// change it at once each make their own.
func replace(dir, entry string, made func(aside string) error) error {
	aside := filepath.Join(dir, fmt.Sprintf("aside-%d-%d-%s", os.Getpid(), asides.Add(1), filepath.Base(entry)))

	if err := os.Remove(aside); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("replace %s: %w", entry, err)
	}

	if err := made(aside); err != nil {
		return fmt.Errorf("make %s: %w", entry, err)
	}

	if err := xos.Rename(aside, entry); err != nil {
		return fmt.Errorf("make %s: %w", entry, err)
	}

	return nil
}

// exe is what the name of a program's file ends with on this system.
func exe() string {
	if runtime.GOOS == windows {
		return ".exe"
	}

	return ""
}
