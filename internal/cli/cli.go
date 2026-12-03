// Package cli is hermetic's command line: it reads what was typed and the
// environment, puts the other packages together, and is the only one that prints.
//
//	hermetic lock                      resolve the manifest into the lock
//	hermetic install                   fetch what the lock names for this host
//	hermetic exec [--explain] -- …     run a command in the sealed environment
//	hermetic list                      the project's tools, and what each gives up
//	hermetic show <tool>               everything about one tool
//	hermetic which <name>              the file a name runs
//	hermetic path <tool>               the directory a tool is unpacked in
//	hermetic root                      where hermetic keeps its files
//	hermetic version
package cli

import (
	"context"
	"crypto/x509"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"runtime/debug"

	"github.com/mycophonic/primordium/filesystem"
	"github.com/mycophonic/primordium/filesystem/flock"

	"github.com/forkcloser/hermetic/internal/fetch"
	"github.com/forkcloser/hermetic/internal/lockfile"
	"github.com/forkcloser/hermetic/internal/platform"
	"github.com/forkcloser/hermetic/internal/prepare"
	"github.com/forkcloser/hermetic/internal/project"
	"github.com/forkcloser/hermetic/internal/resolve"
	"github.com/forkcloser/hermetic/internal/root"
	"github.com/forkcloser/hermetic/internal/run"
	"github.com/forkcloser/hermetic/internal/seal"
	"github.com/forkcloser/hermetic/internal/store"
)

// Exit statuses of hermetic itself. A command run by exec exits with its own.
const (
	// ExitFailure is the status of a command that failed.
	ExitFailure = 1
	// ExitUsage is the status of a command line hermetic does not understand.
	ExitUsage = 2
	// ExitNotFound is the status of exec for a command the environment does not
	// provide, as a shell's.
	ExitNotFound = 127
)

const usage = `usage:
  hermetic lock [--offline]        resolve the manifest into the lock
  hermetic install [--offline]     fetch what the lock names for this host
  hermetic exec [--offline] [--explain] -- <command> [<argument>…]
                                   run a command in the sealed environment
  hermetic list [--json]           the project's tools, and what each gives up
  hermetic show [--json] <tool>    everything about one tool
  hermetic which [--offline] [--json] <name>
                                   the file a name runs
  hermetic path [--offline] [--json] <tool>
                                   the directory a tool is unpacked in
  hermetic root [--json]           where hermetic keeps its files
  hermetic version
`

var errUsage = errors.New("usage")

// App is one run of the command line.
type App struct {
	// Args is what was typed after the program's name.
	Args []string
	// Environ is the caller's environment, in the form of [os.Environ].
	Environ []string
	// Platform gives the root's locations when Environ names no root.
	Platform func() (root.Locations, error)
	// Dir is the working directory.
	Dir string
	// Version is the version of this hermetic, which a manifest may require a
	// minimum of.
	Version string
	// Executable is the path of hermetic itself, which a sealed environment
	// provides under hermetic's name. Empty, it provides none.
	Executable string
	// Stdout receives what a command reports; Stderr, progress and errors.
	Stdout, Stderr io.Writer
	// Roots is the certificate authorities trusted, the system's when nil.
	Roots *x509.CertPool
}

// Main runs the command line of this process, and returns the status to exit
// with.
func Main() int {
	dir, err := os.Getwd()
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)

		return ExitFailure
	}

	self, err := os.Executable()
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)

		return ExitFailure
	}

	app := App{
		Args: os.Args[1:], Environ: os.Environ(), Platform: root.Platform,
		Dir: dir, Executable: self, Stdout: os.Stdout, Stderr: os.Stderr,
	}

	if info, read := debug.ReadBuildInfo(); read {
		app.Version = info.Main.Version
	}

	return app.Run(context.Background())
}

// Run runs the command line and returns its exit status. An exec that succeeds
// does not return where the system lets a process be replaced.
func (a App) Run(ctx context.Context) int {
	err := a.dispatch(ctx)

	switch {
	case err == nil:
		return 0
	case errors.Is(err, errUsage):
		fmt.Fprint(a.Stderr, usage)

		return ExitUsage
	}

	if status, exited := exitStatus(err); exited {
		return status
	}

	fmt.Fprintf(a.Stderr, "error: %v\n", err)

	if errors.Is(err, run.ErrNotFound) {
		return ExitNotFound
	}

	return ExitFailure
}

func (a App) dispatch(ctx context.Context) error {
	if len(a.Args) == 0 {
		return errUsage
	}

	command, arguments := a.Args[0], a.Args[1:]

	switch command {
	case "version":
		return a.version(arguments)
	case "lock":
		return a.lock(ctx, arguments)
	case "install":
		return a.install(ctx, arguments)
	case "exec":
		return a.exec(ctx, arguments)
	case "list":
		return a.list(arguments)
	case "show":
		return a.show(arguments)
	case "which":
		return a.which(ctx, arguments)
	case "path":
		return a.path(ctx, arguments)
	case "root":
		return a.root(arguments)
	default:
		return errUsage
	}
}

// flags parses a command's arguments, and returns those that are not flags.
func flags(command string, arguments []string, define func(*flag.FlagSet)) ([]string, error) {
	set := flag.NewFlagSet(command, flag.ContinueOnError)
	set.SetOutput(io.Discard)

	if define != nil {
		define(set)
	}

	if err := set.Parse(arguments); err != nil {
		return nil, errUsage
	}

	return set.Args(), nil
}

func (a App) version(arguments []string) error {
	if rest, err := flags("version", arguments, nil); err != nil || len(rest) != 0 {
		return errUsage
	}

	version := a.Version
	if version == "" {
		version = "unknown"
	}

	fmt.Fprintln(a.Stdout, version)

	return nil
}

// session is what every command that touches a project works with.
type session struct {
	settings root.Settings
	project  project.Project
	store    *store.Store
	fetch    *fetch.Client
}

// locate reads hermetic's settings and finds the project, and touches nothing.
func (a App) locate() (root.Settings, project.Project, error) {
	settings, err := root.Read(a.Environ, a.Platform)
	if err != nil {
		return root.Settings{}, project.Project{}, err
	}

	found, err := project.Find(a.Dir, settings.Project)
	if err != nil {
		return root.Settings{}, project.Project{}, err
	}

	if err := found.Manifest.CheckHermetic(a.Version); err != nil {
		return root.Settings{}, project.Project{}, err
	}

	return settings, found, nil
}

// open is the project with the root's store; offline is what the command line
// asked, besides what the environment says.
func (a App) open(offline bool) (session, error) {
	settings, found, err := a.locate()
	if err != nil {
		return session{}, err
	}

	settings.Offline = settings.Offline || offline

	held, err := store.Open(settings.Root.Store(), settings.Root.Verified(), store.Limits{})
	if err != nil {
		return session{}, err
	}

	return session{
		settings: settings,
		project:  found,
		store:    held,
		fetch:    fetch.New(fetch.Options{Offline: settings.Offline, Roots: a.Roots}),
	}, nil
}

// offlineFlag defines the flag every command that may reach the network takes.
func offlineFlag(set *flag.FlagSet, offline *bool) {
	set.BoolVar(offline, "offline", false, "make any network access an error")
}

func (a App) report(line string) {
	fmt.Fprintln(a.Stderr, line)
}

func (a App) lock(ctx context.Context, arguments []string) error {
	offline := false

	rest, err := flags("lock", arguments, func(set *flag.FlagSet) { offlineFlag(set, &offline) })
	if err != nil || len(rest) != 0 {
		return errUsage
	}

	opened, err := a.open(offline)
	if err != nil {
		return err
	}

	// One writer of the lock at a time: a second waits, then finds what the first
	// resolved and fetches nothing again.
	done, err := writing(opened.settings.Root.Writing(opened.project.Repository, opened.project.Dir))
	if err != nil {
		return err
	}

	defer done()

	resolver := resolve.Resolver{Store: opened.store, Fetch: opened.fetch, Report: a.report}

	lock, err := resolver.Lock(ctx, opened.project.Manifest, previousLock(opened.project))
	if err != nil {
		return err
	}

	return replace(opened.project.LockPath(), lock.Render())
}

// writing waits for the lock on the file at path, creating it, and returns what
// gives the lock back.
func writing(path string) (func(), error) {
	if err := os.MkdirAll(filepath.Dir(path), stateDirectoryMode); err != nil {
		return nil, fmt.Errorf("lock the project: %w", err)
	}

	// #nosec G304 -- a path under hermetic's root, of hermetic's own making.
	file, err := os.OpenFile(path, os.O_RDONLY|os.O_CREATE, lockMode)
	if err == nil {
		err = file.Close()
	}

	if err != nil {
		return nil, fmt.Errorf("lock the project: %w", err)
	}

	held, err := flock.Lock(path)
	if err != nil {
		return nil, fmt.Errorf("lock the project: %w", err)
	}

	return func() {
		_ = flock.Unlock(held)
	}, nil
}

// previousLock is the lock the project has, for what it still resolves; an absent
// or unreadable one resolves nothing, and locking writes it anew.
func previousLock(of project.Project) lockfile.Lock {
	content, err := os.ReadFile(of.LockPath())
	if err != nil {
		return lockfile.Lock{}
	}

	previous, err := lockfile.Parse(content)
	if err != nil {
		return lockfile.Lock{}
	}

	return previous
}

// replace writes a file whole: a reader sees the old content or the new, never a
// part of either.
func replace(path string, content []byte) error {
	if err := filesystem.WriteFile(path, content, lockMode); err != nil {
		return fmt.Errorf("write %s: %w", path, err)
	}

	return nil
}

const (
	lockMode           = 0o644
	stateDirectoryMode = 0o755
)

// tools makes the project ready for this host, and returns its tools directory.
func (a App) tools(ctx context.Context, opened session) (string, error) {
	lock, err := opened.project.Lock()
	if err != nil {
		return "", err
	}

	host, err := platform.Host()
	if err != nil {
		return "", err
	}

	preparer := prepare.Preparer{
		Root: opened.settings.Root, Store: opened.store, Fetch: opened.fetch,
		Report: a.report, Self: a.Executable,
	}

	return preparer.Tools(ctx, opened.project, lock, host)
}

func (a App) install(ctx context.Context, arguments []string) error {
	offline := false

	rest, err := flags("install", arguments, func(set *flag.FlagSet) { offlineFlag(set, &offline) })
	if err != nil || len(rest) != 0 {
		return errUsage
	}

	opened, err := a.open(offline)
	if err != nil {
		return err
	}

	_, err = a.tools(ctx, opened)

	return err
}

func (a App) exec(ctx context.Context, arguments []string) error {
	explain, offline := false, false

	command, err := flags("exec", arguments, func(set *flag.FlagSet) {
		offlineFlag(set, &offline)
		set.BoolVar(&explain, "explain", false, "list each variable and the layer that let it in")
	})
	if err != nil || (len(command) == 0 && !explain) {
		return errUsage
	}

	opened, err := a.open(offline)
	if err != nil {
		return err
	}

	tools, err := a.tools(ctx, opened)
	if err != nil {
		return err
	}

	// With no one directory to name, a command that calls hermetic finds the
	// root as this process did: by the platform's own variables, which pass.
	home, _ := opened.settings.Root.Home()

	sealed := seal.Environment(seal.Rules{
		Tools:   tools,
		Path:    opened.project.Manifest.Paths(opened.project.Dir),
		Pass:    opened.project.Manifest.PassEnv,
		Set:     opened.project.Manifest.Environment(opened.project.Dir),
		Home:    home,
		Project: opened.project.Dir,
		Offline: opened.settings.Offline,
	}, a.Environ, runtime.GOOS)

	if explain {
		for _, variable := range sealed {
			// What the caller passes may be a secret, and this output is kept in
			// logs.
			if variable.Layer.FromCaller() {
				fmt.Fprintf(a.Stdout, "%s (value not shown)\t%s\n", variable.Name, variable.Layer)

				continue
			}

			fmt.Fprintf(a.Stdout, "%s=%s\t%s\n", variable.Name, variable.Value, variable.Layer)
		}

		return nil
	}

	return run.Command(command, seal.Strings(sealed))
}
