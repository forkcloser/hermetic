// Package root reads hermetic's own variables and names every path hermetic reads
// and writes for a principal.
//
// A principal that names a root has everything under that one directory: a
// second principal is one variable, and a sandbox is one rule. One that names
// none has it where its operating system puts an application's configuration,
// data, state and cache.
//
// Nothing else in hermetic reads a HERMETIC_ variable or builds one of these
// paths.
package root

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	xos "go.farcloser.world/xos"

	"github.com/forkcloser/hermetic/internal/index"
)

// usesFile is the name of the file of [Root.Uses] in a working tree's directory.
const usesFile = "uses"

// The variables hermetic reads. Any other name starting with [Prefix] is refused.
const (
	// Prefix starts the name of every variable that is hermetic's.
	Prefix = "HERMETIC_"
	// HomeVariable names the root.
	HomeVariable = Prefix + "HOME"
	// ProjectVariable names the project of a process outright, whatever its
	// working directory.
	ProjectVariable = Prefix + "PROJECT"
	// OfflineVariable, set to "1", turns any network access into an error.
	OfflineVariable = Prefix + "OFFLINE"
	// GitHubTokenVariable holds the token hermetic presents to GitHub. It is
	// hermetic's own: the ambient GITHUB_TOKEN is another program's.
	GitHubTokenVariable = Prefix + "GITHUB_TOKEN"
)

var (
	// ErrUnknownVariable is the error for a HERMETIC_ variable hermetic does not
	// read: a misspelt name must fail, not be ignored.
	ErrUnknownVariable = errors.New("not a variable hermetic reads")
	// ErrValue is the error for a variable hermetic reads whose value it cannot
	// use.
	ErrValue = errors.New("unusable value")
)

// Settings is what the environment says to hermetic.
type Settings struct {
	// Root is the directory named by [HomeVariable], or the platform's
	// locations when it is not set.
	Root Root
	// Project is the directory named by [ProjectVariable], or empty.
	Project string
	// Offline is whether [OfflineVariable] is set.
	Offline bool
	// GitHubToken is the value of [GitHubTokenVariable], or empty.
	GitHubToken string
}

// Locations is the directories a root is made of when no single one is named.
type Locations struct {
	// Config holds what the principal wrote: host configuration, policy, the
	// global manifest.
	Config string
	// Data holds what hermetic installed: the store's trees, the links.
	Data string
	// Cache holds what hermetic can fetch again: the files it downloaded.
	Cache string
	// State holds what hermetic recorded on this machine: what was allowed, what
	// it prepared for each project.
	State string
}

// Said is what an environment says with hermetic's variables, held to their
// rules and to nothing of the file system: what [Read] makes its settings of,
// and all that the launcher reads.
type Said struct {
	// Home is the directory [HomeVariable] names, cleaned, and Named whether
	// the variable is set.
	Home  string
	Named bool
	// Project is the directory named by [ProjectVariable], cleaned, or empty.
	Project string
	// Offline is whether [OfflineVariable] is set.
	Offline bool
	// GitHubToken is the value of [GitHubTokenVariable], or empty.
	GitHubToken string
}

// Variables reads hermetic's variables from an environment, in the form of
// [os.Environ]. It fails on a HERMETIC_ variable hermetic does not know and on a
// value it cannot use: a directory that is not an absolute path, a switch that
// is neither 1 nor 0.
func Variables(environ []string) (Said, error) {
	var said Said

	for _, entry := range environ {
		name, value, _ := strings.Cut(entry, "=")
		if !strings.HasPrefix(name, Prefix) {
			continue
		}

		switch name {
		case HomeVariable:
			said.Home, said.Named = value, true
		case ProjectVariable:
			if !filepath.IsAbs(value) {
				return Said{}, fmt.Errorf("%w: %s=%q is not an absolute path", ErrValue, name, value)
			}

			said.Project = filepath.Clean(value)
		case OfflineVariable:
			switch value {
			case "1":
				said.Offline = true
			case "0", "":
				said.Offline = false
			default:
				return Said{}, fmt.Errorf("%w: %s=%q is neither 1 nor 0", ErrValue, name, value)
			}
		case GitHubTokenVariable:
			said.GitHubToken = value
		default:
			return Said{}, fmt.Errorf("%w: %s (hermetic reads %s)", ErrUnknownVariable, name, known())
		}
	}

	if !said.Named {
		return said, nil
	}

	if !filepath.IsAbs(said.Home) {
		return Said{}, fmt.Errorf("%w: %s=%q is not an absolute path; it names hermetic's root",
			ErrValue, HomeVariable, said.Home)
	}

	said.Home = filepath.Clean(said.Home)

	return said, nil
}

// Read takes hermetic's settings from an environment, in the form of
// [os.Environ]. It fails as [Variables] does, and on a root where an earlier
// hermetic kept its files ([ErrLegacy]). platform is asked for the root's
// locations only when the environment names no root, which is an error when
// platform is nil; [Platform] is the one of this process.
func Read(environ []string, platform func() (Locations, error)) (Settings, error) {
	said, err := Variables(environ)
	if err != nil {
		return Settings{}, err
	}

	settings := Settings{Project: said.Project, Offline: said.Offline, GitHubToken: said.GitHubToken}

	if !said.Named {
		found, err := under(platform)
		if err != nil {
			return Settings{}, err
		}

		settings.Root = found

		return settings, found.refuseLegacy()
	}

	settings.Root = Root{home: said.Home, config: said.Home, data: said.Home, state: said.Home, cache: said.Home}

	return settings, settings.Root.refuseLegacy()
}

// under is the root at the locations platform gives.
func under(platform func() (Locations, error)) (Root, error) {
	if platform == nil {
		return Root{}, fmt.Errorf("%w: %s is not set; it names hermetic's root", ErrValue, HomeVariable)
	}

	found, err := platform()
	if err != nil {
		return Root{}, fmt.Errorf("%s is not set, and this system gives no place for hermetic: %w", HomeVariable, err)
	}

	for _, dir := range []string{found.Config, found.Data, found.State, found.Cache} {
		if !filepath.IsAbs(dir) {
			return Root{}, fmt.Errorf(
				"%w: %q, a place this system gives hermetic, is not an absolute path",
				ErrValue,
				dir,
			)
		}
	}

	return Root{
		config: filepath.Clean(found.Config),
		data:   filepath.Clean(found.Data),
		state:  filepath.Clean(found.State),
		cache:  filepath.Clean(found.Cache),
	}, nil
}

func known() string {
	names := []string{HomeVariable, ProjectVariable, OfflineVariable, GitHubTokenVariable}
	slices.Sort(names)

	return strings.Join(names, ", ")
}

// Root is everything hermetic reads or writes for one principal. The zero value is
// no root; [Read] makes one.
type Root struct {
	// home is the one directory, when one was named.
	home                       string
	config, data, state, cache string
}

// Home is the one directory that holds the whole root, and whether there is one:
// there is none when the root is at the platform's locations.
func (r Root) Home() (string, bool) {
	return r.home, r.home != ""
}

// Config is where the principal's own files are: host configuration, policy, the
// global manifest.
func (r Root) Config() string {
	return r.config
}

// Data is where what hermetic installed is: the store's trees, the links.
func (r Root) Data() string {
	return r.data
}

// State is where what hermetic recorded on this machine is: what was allowed,
// what it prepared for each project.
func (r Root) State() string {
	return r.state
}

// HostConfiguration is the one file in which the principal says what holds for
// every project.
func (r Root) HostConfiguration() string {
	return filepath.Join(r.config, "config.toml")
}

// Cache is where what hermetic can fetch again is: the files it downloaded.
func (r Root) Cache() string {
	return r.cache
}

// Store is where packages are kept unpacked. hermetic alone writes it, and
// runs what it holds unread: it is never restored from a cache.
func (r Root) Store() string {
	return filepath.Join(r.data, "store")
}

// Downloads is where files are kept as they were downloaded, by digest: the one
// part of the root a CI cache may hold, since a file of it is read and held to
// its digest whenever it is unpacked. It is never [Root.Store], so that caching
// it takes nothing hermetic runs from; and where the root is not one directory
// it is a place the system may empty: nothing that is installed needs it.
func (r Root) Downloads() string {
	return filepath.Join(r.cache, "downloads")
}

// Trust is where the trust roots evidence is verified against are kept between
// runs, as last refreshed.
func (r Root) Trust() string {
	return filepath.Join(r.state, "trust")
}

// Environments is where the tools directories are, each in a directory named
// after the digest of its record. It is no deeper in the root than this: a
// program on Windows that starts a tool by a path of 260 characters fails, and
// the root and the tool's own name are in that path too.
func (r Root) Environments() string {
	return filepath.Join(r.state, "env")
}

// Checkout is the directory holding what hermetic prepared for one working tree:
// repository is the directory its approval is bound to, checkout the project
// directory. Both are named by a digest of their path, which no project chooses.
func (r Root) Checkout(repository, checkout string) string {
	return index.Checkout(r.state, repository, checkout)
}

// Uses is the file recording when a working tree was last prepared, and what
// of the store it runs from.
func (r Root) Uses(repository, checkout string) string {
	return filepath.Join(r.Checkout(repository, checkout), usesFile)
}

// EveryUses is the file of [Root.Uses] for each working tree the root holds a
// directory for, whether that file is there or not.
func (r Root) EveryUses() ([]string, error) {
	// The directories are read, one level after the other: the root's own path
	// is no pattern, whatever its name holds.
	repositories, err := directories(filepath.Join(r.state, "projects"))
	if err != nil {
		return nil, err
	}

	var records []string

	for _, repository := range repositories {
		checkouts, err := directories(filepath.Join(repository, "checkouts"))
		if err != nil {
			return nil, err
		}

		for _, checkout := range checkouts {
			records = append(records, filepath.Join(checkout, usesFile))
		}
	}

	return records, nil
}

// directories is the directories a directory holds, and none when it is not
// there or is not one.
func directories(dir string) ([]string, error) {
	held, err := xos.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}

	if err != nil {
		if found, looked := os.Stat(dir); looked == nil && !found.IsDir() {
			return nil, nil
		}

		return nil, fmt.Errorf("list %s: %w", dir, err)
	}

	var dirs []string

	for _, each := range held {
		path := filepath.Join(dir, each.Name())

		// A link to a directory is one, as it is for whoever writes under it,
		// and a link to nothing is nothing. What cannot be looked at is not
		// passed over: it may be a directory.
		found, err := os.Stat(path)

		switch {
		case errors.Is(err, fs.ErrNotExist):
		case err != nil:
			return nil, fmt.Errorf("list %s: %w", dir, err)
		case found.IsDir():
			dirs = append(dirs, path)
		}
	}

	return dirs, nil
}

// Writing is the file a command locks while it writes the lock of the project
// in a working tree. It is in the root and not beside the lock, so that nothing
// of it is ever committed.
func (r Root) Writing(repository, checkout string) string {
	return filepath.Join(r.Checkout(repository, checkout), "writing")
}

// Repository is the directory holding what hermetic recorded for a repository,
// whatever the working tree: what was allowed there.
func (r Root) Repository(repository string) string {
	return index.Repository(r.state, repository)
}

// Approval is the file recording what was allowed of one project of a
// repository, whatever the working tree: within is where the project is in
// its own.
func (r Root) Approval(repository, within string) string {
	return index.Approval(r.state, repository, within)
}

// ProjectState is what the root keeps of a repository for its tools to write
// to, whatever working tree they run in: a manifest's {state}.
func (r Root) ProjectState(repository string) string {
	return filepath.Join(r.Repository(repository), "state")
}

// Shared is what the root keeps for the tools of every project to write to: a
// manifest's {shared}.
func (r Root) Shared() string {
	return filepath.Join(r.data, "shared")
}

// Links is the directory of the links: the one a principal puts on PATH.
func (r Root) Links() string {
	return filepath.Join(r.data, "bin")
}

// Launcher is where the launcher the links point at is kept.
func (r Root) Launcher() string {
	return filepath.Join(r.data, "libexec")
}

// LauncherRoot is the file telling the launcher which root it belongs to.
func (r Root) LauncherRoot() string {
	return filepath.Join(r.data, index.RootFile)
}
