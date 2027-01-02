// Command hermetic-launch is what every link in a root's links directory points
// at. Called by a tool's name, it runs that tool as the project of the current
// directory provides it, in the project's sealed environment, or in the
// caller's for a tool the manifest says runs unsealed, from what hermetic
// last prepared; where no project runs the name, as the root's global manifest
// provides it; it calls hermetic when what was prepared is not current, and
// stands aside for the next command of that name when neither provides it.
//
// It reads no manifest, opens no connection and grants nothing: it replays what
// hermetic decided.
package main

import (
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/forkcloser/hermetic/internal/index"
	"github.com/forkcloser/hermetic/internal/locate"
	"github.com/forkcloser/hermetic/internal/root"
	"github.com/forkcloser/hermetic/internal/run"
	"github.com/forkcloser/hermetic/internal/seal"
)

const (
	exitFailure  = 1
	exitNotFound = 127

	windows = "windows"
	// extension is what the file of a program ends with on Windows.
	extension = ".exe"
)

func main() {
	os.Exit(launch(os.Args, os.Environ()))
}

// launch runs the name argv was called by, and returns the status to exit with
// when the command did not take this process's place.
func launch(argv, environ []string) int {
	name := filepath.Base(argv[0])

	// A caller spells the extension in the case it likes. The name too, on
	// any system: it is matched without regard to case ([index.Called]).
	if cut := len(
		name,
	) - len(
		extension,
	); runtime.GOOS == windows && cut > 0 &&
		strings.EqualFold(name[cut:], extension) {
		name = name[:cut]
	}

	// The variables are held to hermetic's rules here too: a call this launcher
	// answers alone must not take what hermetic would have refused.
	said, err := root.Variables(environ)
	if err != nil {
		fmt.Fprintf(os.Stderr, "hermetic: %v\n", err)

		return exitFailure
	}

	// What a launcher that stood aside said of the name, when it is this file
	// it handed over to. A launcher that cannot say its own file takes nothing.
	self, _ := os.Executable()
	environ = run.Started(self, environ)

	// In a project's tools directory, the name is that directory's to say.
	if tools, record, placed := within(); placed {
		return provided(tools, record, name, argv, environ)
	}

	held, err := belonging()
	if err != nil {
		fmt.Fprintf(os.Stderr, "hermetic: %s: %v; to repair: hermetic allow\n", name, err)

		return exitFailure
	}

	command := append([]string{name}, argv[1:]...)

	entry, state := prepared(held, name, said)

	// A name no project runs here is the global manifest's to run, and what the
	// project said of standing aside is said all the same.
	aside := ""
	if state == through {
		aside = entry.Says
		entry, state = global(held, name, said)
	}

	// Hermetic, when it is asked, says it itself.
	if aside != "" && state != stale {
		fmt.Fprintln(os.Stderr, aside)
	}

	switch state {
	case fresh:
		return replay(entry, command, environ, said.Offline)
	case through:
		next, err := run.After(name, held.Links, environ)
		if err != nil {
			return status(err)
		}

		command[0] = run.Under(next, name)

		return status(run.File(next, command, run.Passing(next, environ)))
	default:
		// With the links directory the name was called through, which is not
		// the one of the root hermetic reads when the caller names another.
		asked := append([]string{"hermetic", "launch", "--after", held.Links, name, "--"}, argv[1:]...)

		return status(run.File(held.Hermetic, asked, environ))
	}
}

// replay runs a command as the entry of its name says: under the name the
// project writes, with the project's locations made, in the sealed environment
// or, for a tool that runs unsealed, in the caller's.
func replay(entry index.Entry, command, environ []string, offline bool) int {
	command[0] = entry.Name

	for _, each := range entry.Locations {
		if err := each.Make(); err != nil {
			fmt.Fprintf(os.Stderr, "hermetic: %s: a location of the project: %v\n", entry.Name, err)

			return exitFailure
		}
	}

	rules := entry.Rules

	if entry.Unsealed {
		return status(run.In(rules.Tools, command, seal.Unsealed(rules, environ, runtime.GOOS)))
	}

	rules.Offline = offline

	return status(run.Command(command, seal.Strings(seal.Environment(rules, environ, runtime.GOOS))))
}

// within is the tools directory this launcher is a name of, when it is one,
// with what hermetic recorded of it: there a name runs its file in the
// environment of whoever calls it, which is sealed already.
func within() (string, index.Tools, bool) {
	self, err := os.Executable()
	if err != nil {
		return "", index.Tools{}, false
	}

	tools := filepath.Dir(self)

	record, err := index.ReadTools(filepath.Join(filepath.Dir(tools), index.ToolsFile))
	if err != nil {
		return "", index.Tools{}, false
	}

	return tools, record, true
}

// provided runs a name of a tools directory: its file where the store holds
// it, and otherwise hermetic, which fetches the tool first.
func provided(tools string, record index.Tools, name string, argv, environ []string) int {
	name, known := index.Called(maps.Keys(record.Names), name)
	if !known {
		fmt.Fprintf(os.Stderr, "hermetic: %s is not a name of %s\n", filepath.Base(argv[0]), tools)

		return exitNotFound
	}

	named := record.Names[name]

	if _, err := os.Stat(named.File); err == nil {
		command := append([]string{run.Under(named.File, name)}, argv[1:]...)

		return status(run.File(named.File, command, environ))
	}

	if record.Hermetic == "" {
		fmt.Fprintf(os.Stderr, "hermetic: %s is not in the store; to fetch it: hermetic install\n", name)

		return exitFailure
	}

	asked := append([]string{"hermetic", "launch", "--in", tools, name, "--"}, argv[1:]...)

	return status(run.File(record.Hermetic, asked, environ))
}

// belonging is the root this launcher is of: a file hermetic wrote in the
// directory above the launcher's own, which holds the links directory and the
// launcher's alike.
func belonging() (index.Root, error) {
	self, err := os.Executable()
	if err != nil {
		return index.Root{}, fmt.Errorf("find the launcher: %w", err)
	}

	if self, err = filepath.EvalSymlinks(self); err != nil {
		return index.Root{}, fmt.Errorf("find the launcher: %w", err)
	}

	found, err := index.ReadRoot(filepath.Join(filepath.Dir(filepath.Dir(self)), index.RootFile))
	if err != nil {
		return index.Root{}, fmt.Errorf("find the launcher's root: %w", err)
	}

	return found, nil
}

// What the launcher has for a name.
const (
	// stale is nothing it can replay: hermetic decides.
	stale = iota
	// fresh is an entry that says what the name runs.
	fresh
	// through is a name that is not run here by what was asked: no project
	// runs it, or the global manifest does not provide it.
	through
)

// prepared is what hermetic last wrote for a name in the project of this
// process, when it can still be relied on.
func prepared(held index.Root, name string, said root.Said) (index.Entry, int) {
	// A caller that names another root is answered by that root's own records.
	if said.Home != held.Home {
		return index.Entry{}, stale
	}

	project := said.Project

	if project == "" {
		dir, err := os.Getwd()
		if err != nil {
			return index.Entry{}, stale
		}

		if project, err = locate.Nearest(dir); err != nil {
			return index.Entry{}, through
		}
	}

	project, err := filepath.EvalSymlinks(project)
	if err != nil {
		return index.Entry{}, stale
	}

	repository, err := locate.Repository(project)
	if err != nil {
		return index.Entry{}, stale
	}

	path, err := index.Path(held.State, repository, project, name)
	if err != nil {
		return index.Entry{}, stale
	}

	return replayed(path, name)
}

// global is what hermetic last wrote for a name in the root's global manifest,
// when it can still be relied on.
func global(held index.Root, name string, said root.Said) (index.Entry, int) {
	// A process that names its project sees that project alone: nothing of
	// the global manifest is in a sealed environment, which always names one.
	if held.Global == "" || said.Project != "" {
		return index.Entry{}, through
	}

	if _, err := os.Lstat(held.Global); err != nil {
		return index.Entry{}, through
	}

	// Hermetic records the manifest under its directory as the system
	// resolves it, as it does a project.
	dir, err := filepath.EvalSymlinks(filepath.Dir(held.Global))
	if err != nil {
		return index.Entry{}, stale
	}

	path, err := index.Path(held.State, dir, dir, name)
	if err != nil {
		return index.Entry{}, stale
	}

	return replayed(path, name)
}

// replayed is the entry at path, when it is one for name that can be relied on.
func replayed(path, name string) (index.Entry, int) {
	entry, err := index.Read(path)
	if err != nil || !entry.Fresh(name) {
		return index.Entry{}, stale
	}

	if entry.Through {
		return entry, through
	}

	return entry, fresh
}

// status is the exit status for what running a command returned.
func status(err error) int {
	if err == nil {
		return 0
	}

	if code, exited := run.Exited(err); exited {
		return code
	}

	// Never taken for the tool's own line: it says whose it is.
	fmt.Fprintf(os.Stderr, "hermetic: %v\n", err)

	if errors.Is(err, run.ErrNotFound) {
		return exitNotFound
	}

	return exitFailure
}
