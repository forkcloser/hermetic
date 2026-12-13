// Command hermetic-launch is what every link in a root's links directory points
// at. Called by a tool's name, it runs that tool as the project of the current
// directory provides it, in the project's sealed environment, from what hermetic
// last prepared; it calls hermetic when that is not current, and stands aside
// for the next command of that name when no project provides it.
//
// It imports the standard library and nothing else, reads no manifest, opens no
// connection and grants nothing: it replays what hermetic decided.
package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/forkcloser/hermetic/internal/index"
	"github.com/forkcloser/hermetic/internal/locate"
	"github.com/forkcloser/hermetic/internal/run"
	"github.com/forkcloser/hermetic/internal/seal"
)

const (
	exitFailure  = 1
	exitNotFound = 127

	homeVariable    = "HERMETIC_HOME"
	projectVariable = "HERMETIC_PROJECT"
	offlineVariable = "HERMETIC_OFFLINE"

	windows = "windows"
)

func main() {
	os.Exit(launch(os.Args, os.Environ()))
}

// launch runs the name argv was called by, and returns the status to exit with
// when the command did not take this process's place.
func launch(argv, environ []string) int {
	name := filepath.Base(argv[0])
	if runtime.GOOS == windows {
		name = strings.TrimSuffix(strings.ToLower(name), ".exe")
	}

	root, err := belonging()
	if err != nil {
		fmt.Fprintf(os.Stderr, "hermetic: %s: %v; to repair: hermetic allow\n", name, err)

		return exitFailure
	}

	command := append([]string{name}, argv[1:]...)

	switch entry, state := prepared(root, name, environ); state {
	case fresh:
		rules := entry.Rules
		rules.Offline = value(environ, offlineVariable) == "1"

		return status(run.Command(command, seal.Strings(seal.Environment(rules, environ, runtime.GOOS))))
	case through:
		next, err := run.After(name, root.Links, environ)
		if err != nil {
			return status(err)
		}

		return status(run.File(next, command, environ))
	default:
		asked := append([]string{"hermetic", "launch", name, "--"}, argv[1:]...)

		return status(run.File(root.Hermetic, asked, environ))
	}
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
	// through is a name no project provides here.
	through
)

// prepared is what hermetic last wrote for a name in the project of this
// process, when it can still be relied on.
func prepared(root index.Root, name string, environ []string) (index.Entry, int) {
	// A caller that names another root is answered by that root's own records.
	if value(environ, homeVariable) != root.Home {
		return index.Entry{}, stale
	}

	project := value(environ, projectVariable)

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

	path, err := index.Path(root.State, repository, project, name)
	if err != nil {
		return index.Entry{}, stale
	}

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

// value is the value of a variable in an environment, the last when it is set
// more than once.
func value(environ []string, name string) string {
	found := ""

	for _, entry := range environ {
		if key, rest, cut := strings.Cut(entry, "="); cut && key == name {
			found = rest
		}
	}

	return found
}
