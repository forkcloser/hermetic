// Package cli is hermetic's command line: it reads what was typed and the
// environment, puts the other packages together, and is the only one that prints.
//
//	hermetic lock                      resolve the manifest into the lock
//	hermetic update [<tool>[@<v>]…]    take later versions, and lock them
//	hermetic outdated                  what update would take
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
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"slices"
	"strconv"
	"strings"
	"time"

	filesystem "go.farcloser.world/filesystem"
	"go.farcloser.world/filesystem/flock"
	xos "go.farcloser.world/xos"

	"github.com/forkcloser/hermetic/internal/drawn"
	"github.com/forkcloser/hermetic/internal/fetch"
	"github.com/forkcloser/hermetic/internal/github"
	"github.com/forkcloser/hermetic/internal/lockfile"
	"github.com/forkcloser/hermetic/internal/manifest"
	"github.com/forkcloser/hermetic/internal/platform"
	"github.com/forkcloser/hermetic/internal/prepare"
	"github.com/forkcloser/hermetic/internal/project"
	"github.com/forkcloser/hermetic/internal/resolve"
	"github.com/forkcloser/hermetic/internal/root"
	"github.com/forkcloser/hermetic/internal/run"
	"github.com/forkcloser/hermetic/internal/seal"
	"github.com/forkcloser/hermetic/internal/store"
	"github.com/forkcloser/hermetic/internal/textfile"
	"github.com/forkcloser/hermetic/internal/verify"
)

// Exit statuses of hermetic itself. A command run by exec exits with its own.
const (
	// ExitFailure is the status of a command that failed.
	ExitFailure = 1
	// ExitUsage is the status of a command line hermetic does not understand.
	ExitUsage = 2
	// ExitStale is the status of a command stopped by a lock that is missing
	// or was not resolved for the manifest: hermetic lock resolves it.
	ExitStale = 10
	// ExitUnverified is the status of a command stopped by a file that is not
	// what was locked, or that nothing authenticates.
	ExitUnverified = 11
	// ExitOffline is the status of a command that needed the network while
	// offline.
	ExitOffline = 12
	// ExitNetwork is the status of a command a server did not answer, or
	// answered under less than the transport requires.
	ExitNetwork = 13
	// ExitUnknown is the status of a command that names what there is not: no
	// project here, or no such tool or name in it.
	ExitUnknown = 14
	// ExitNotFound is the status of exec for a command the environment does not
	// provide, as a shell's.
	ExitNotFound = 127
)

const usage = `usage:
  hermetic init --platforms <platform>[,<platform>]… [--system default|none]
                                   make this directory a project: a manifest
                                   for those platforms, with no tool yet, and
                                   the programs of the host it runs by name (a
                                   shell, sed, grep, awk, diff, cmp, git, and
                                   on macOS what signs; none with none)
  hermetic add <owner>/<repository>[@<version>] [--name <name>] [--signer <workflow>]
               [--ref <ref>] [--exclude <platform>=<why>]…
               [--opt-out <protection>[@<platform>]=<why>]…
                                   describe a tool from its release on GitHub,
                                   and lock it
  hermetic add <https address of a file> [--artifact] [--extract] [--name <name>]
               [--version <version>] [--exclude <platform>=<why>]…
               [--opt-out <protection>[@<platform>]=<why>]…
               [--minisign-signature <address> | --minisign-checksums <address>]
               [--minisign-key <key>]
               [--openpgp-signature <address>] [--openpgp-checksums <address>]
               [--openpgp-key <address>] [--fingerprint <fingerprint>]
                                   describe a tool from the file of one of its
                                   platforms, the others found beside it, and
                                   lock it; with --artifact, a file the project
                                   uses and never runs, kept as it is or
                                   extracted. What vouches for the file is
                                   named, or given up
  hermetic remove <tool>           take a tool out of the manifest and the lock
  hermetic lock [--offline]        resolve the manifest into the lock
  hermetic update [--allow-downgrade] [--allow-replaced] [--no-cooldown] [--accept-signer]
                  [<tool>[@<version>]…]
                                   take the latest version past the cooldown,
                                   or the one named, and lock it
  hermetic outdated                what update would take, and changes nothing
  hermetic verify [--no-opt-outs] [<tool>…]
                                   resolve again from the sources, for every
                                   platform, and hold the result to the lock;
                                   writes nothing, and leaves the store as it
                                   found it
  hermetic install [--offline]     fetch what the lock names for this host
  hermetic exec [--offline] [--explain] -- <command> [<argument>…]
                                   run a command in the sealed environment
  hermetic env [--offline] [--json]
                                   what turns the environment of the shell that
                                   evaluates it into the sealed one: what to
                                   unset and what to set, and no value of the
                                   caller's
  hermetic allow                   show what the manifest decides for the names it
                                   provides, and let them be typed: each runs
                                   sealed, as under exec, wherever in the project
  hermetic disallow                take that back
  hermetic list [--json]           the project's tools, what each gives up, and
                                   the host's programs it runs by name
  hermetic show [--json] <tool>    everything about one tool
  hermetic which [--offline] [--json] <name>
                                   the file a name runs: the project's, and
                                   outside any project the global manifest's
  hermetic path [--offline] [--json] <tool>
                                   the directory a tool is unpacked in
  hermetic locations [--json]      the directories the manifest names for its
                                   tools to write to, each where it is
  hermetic root [--json]           where hermetic keeps its files
  hermetic setup                   install the launcher in the root, make every
                                   link one to it again, and link the names of
                                   the global manifest's tools
  hermetic doctor [--json]         check what a typed name depends on in the
                                   root, and say what repairs it
  hermetic store prune [--unused-for <period>] [--dry-run] [--json]
                                   remove from the store what no project prepared
                                   within the period (30d) runs from, and every
                                   download
  hermetic version

a <tool> is a tool or an artifact of the manifest, by its name; add takes tools
alone.

--global, on init, add, remove, update, lock, outdated, verify, install, list,
show, which, path and locations, makes the manifest the root's own: the tools of the
machine, whatever the directory. Nothing of it is in a project's environment.

exit status, of hermetic's own failures (exec exits with its command's):
  1 failed   2 usage   10 not locked, or stale   11 not verified   12 offline
  13 network   14 no such project, tool or name   127 command not found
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
	// GitHub is where GitHub's API answers, github.com's when empty; GitHubWeb,
	// where that GitHub serves a release's files.
	GitHub, GitHubWeb string
	// Now is the time a release's age is counted to; the clock's when nil.
	Now func() time.Time
	// TrustRoot is the sigstore trust root evidence is verified against, as
	// sigstore's trusted_root.json; the public one, kept fresh, when nil.
	TrustRoot []byte
	// GitHubTrustRoot is the trust root of GitHub's own sigstore, in the same
	// form; GitHub's, kept fresh, when nil.
	GitHubTrustRoot []byte

	// unstarted is what kept the process from naming its working directory or
	// its own file: the failure of whatever command it was asked for.
	unstarted error
	// chosen is set by the command line as it is read.
	chosen *chosen
}

// Main runs the command line of this process, and returns the status to exit
// with.
func Main() int {
	dir, noDirectory := os.Getwd()
	self, noFile := os.Executable()

	// Said by Run, as any failure of the command asked for: env's is written
	// for the shell that evaluates it, too.
	app := App{
		Args: os.Args[1:], Environ: os.Environ(), Platform: root.Platform,
		Dir: dir, Executable: self, Stdout: os.Stdout, Stderr: os.Stderr,
		unstarted: errors.Join(noDirectory, noFile),
	}

	if info, read := debug.ReadBuildInfo(); read {
		app.Version = info.Main.Version
	}

	return app.Run(context.Background())
}

// Run runs the command line and returns its exit status. An exec that succeeds
// does not return where the system lets a process be replaced.
func (a App) Run(ctx context.Context) int {
	// One value for the whole run: every copy of the App a command makes
	// reads what the command line chose from it.
	reading := a
	reading.chosen = &chosen{}

	// What an error says may be a file's own words, a manifest's or a lock's:
	// its rows are the ones hermetic joined, with nothing in one that ends it
	// or moves a terminal.
	ended := a.ended(drawn.Error(reading.dispatch(ctx)))

	// A shell that evaluates nothing succeeds, and goes on with the
	// environment it had: an env that failed, wherever it did, writes the line
	// that fails there with its status. What reads data reads the status.
	if ended != 0 && len(a.Args) > 0 && a.Args[0] == "env" && !asksData(a.Args[1:]) {
		fmt.Fprintf(a.Stdout, "(exit %d)\n", ended)
	}

	return ended
}

// asksData reports whether a command line names --json. It is read from the
// arguments as they are: a failure met before the command reads its flags, or
// in another of them, is one of a command that was asked for data all the same.
//
// Every argument before "--" is read, and the last --json decides, as it does
// where the flags are read: a command line that says yes then no writes a
// shell's words, and its failure is one a shell evaluates.
func asksData(arguments []string) bool {
	asked := false

	for _, argument := range arguments {
		if argument == "--" {
			break
		}

		named, isFlag := strings.CutPrefix(argument, "-")
		if !isFlag {
			continue
		}

		name, value, valued := strings.Cut(strings.TrimPrefix(named, "-"), "=")
		if name != "json" {
			continue
		}

		// A value no flag takes is a failure of what asked for data.
		yes, err := strconv.ParseBool(value)
		asked = !valued || err != nil || yes
	}

	return asked
}

// ended says why a command failed, and returns the status it ends with.
func (a App) ended(err error) int {
	switch {
	case err == nil:
		return 0
	case errors.Is(err, errUsage):
		// A refusal that says what was wrong is worth more than the usage it
		// would be lost in.
		if said, explained := strings.CutPrefix(err.Error(), errUsage.Error()+": "); explained {
			fmt.Fprintf(a.Stderr, "error: %s\n", said)
		} else {
			fmt.Fprint(a.Stderr, usage)
		}

		return ExitUsage
	}

	if status, exited := run.Exited(err); exited {
		return status
	}

	// What launch says is read where a tool's own output was expected.
	if len(a.Args) > 0 && a.Args[0] == "launch" {
		fmt.Fprintf(a.Stderr, "hermetic: %v\n", err)

		return status(err)
	}

	fmt.Fprintf(a.Stderr, "error: %v\n", err)

	if errors.Is(err, project.ErrNone) {
		fmt.Fprintln(a.Stderr, "to make this directory a project: hermetic init --platforms <platform>[,<platform>]…")
	}

	if errors.Is(err, project.ErrNoGlobal) {
		fmt.Fprintln(a.Stderr, "to make it: hermetic init --global --platforms <platform>[,<platform>]…")
	}

	if errors.Is(err, fetch.ErrLimited) && !slices.ContainsFunc(a.Environ, func(set string) bool {
		token, found := strings.CutPrefix(set, root.GitHubTokenVariable+"=")

		return found && token != ""
	}) {
		fmt.Fprintf(a.Stderr, "GitHub allows more to a caller it knows: set %s to a token of yours\n",
			root.GitHubTokenVariable)
	}

	return status(err)
}

// status is the exit status of a failure of hermetic's own: one per thing a
// caller acts on. The network comes before verification: evidence that could
// not be fetched is a failure to retry, not a verdict.
func status(err error) int {
	among := func(targets ...error) bool {
		return slices.ContainsFunc(targets, func(target error) bool { return errors.Is(err, target) })
	}

	switch {
	case among(run.ErrNotFound):
		return ExitNotFound
	case among(lockfile.ErrStale, project.ErrNotLocked):
		return ExitStale
	case among(fetch.ErrOffline):
		return ExitOffline
	case among(fetch.ErrTransport, fetch.ErrStatus, fetch.ErrUnanswered):
		return ExitNetwork
	case among(resolve.ErrUnverified, resolve.ErrReplaced, verify.ErrEvidence, verify.ErrIdentity, verify.ErrTrust,
		store.ErrMismatch, store.ErrCorrupt, ErrOptOuts):
		return ExitUnverified
	case among(ErrUnknown, project.ErrNone, project.ErrNoGlobal):
		return ExitUnknown
	default:
		return ExitFailure
	}
}

func (a App) dispatch(ctx context.Context) error {
	if a.unstarted != nil {
		return a.unstarted
	}

	if len(a.Args) == 0 {
		return errUsage
	}

	command, arguments := a.Args[0], a.Args[1:]

	switch command {
	case "version":
		return a.version(arguments)
	case "init":
		return a.start(ctx, arguments)
	case "lock":
		return a.linking(a.lock(ctx, arguments))
	case "add":
		return a.linking(a.add(ctx, arguments))
	case "remove":
		return a.remove(ctx, arguments)
	case "update":
		return a.linking(a.update(ctx, arguments))
	case "outdated":
		return a.outdated(ctx, arguments)
	case "allow":
		return a.allow(arguments)
	case "disallow":
		return a.disallow(arguments)
	case "launch":
		return a.launch(ctx, arguments)
	case "verify":
		return a.verify(ctx, arguments)
	case "install":
		return a.linking(a.install(ctx, arguments))
	case "exec":
		return a.exec(ctx, arguments)
	case "env":
		return a.env(ctx, arguments)
	case "list":
		return a.list(arguments)
	case "show":
		return a.show(arguments)
	case "which":
		return a.which(ctx, arguments)
	case "path":
		return a.path(ctx, arguments)
	case "locations":
		return a.locations(arguments)
	case "root":
		return a.root(arguments)
	case "setup":
		return a.setup(arguments)
	case "doctor":
		return a.doctor(arguments)
	case "store":
		return a.storeCommand(ctx, arguments)
	default:
		return errUsage
	}
}

// linking links the names of the project a command that succeeded worked on,
// as allow does, so that a name exists before it is first typed: a shell
// remembers where it found a name, and one found elsewhere first stays there.
// A link decides nothing: what it runs is the launcher's to settle at each call,
// by the project and its approval. What cannot be linked is allow's to say.
func (a App) linking(err error) error {
	if err != nil {
		return err
	}

	if settings, found, located := a.locate(); located == nil {
		_ = a.link(settings.Root, typed(found))
	}

	return nil
}

// chosen is what a command line says besides its command's own flags: one
// value for the run, whatever copy of the App reads it.
type chosen struct {
	// global is whether the command works on the root's global manifest, and
	// not on the project of the working directory.
	global bool
}

// global reports whether the command line named the global manifest.
func (a App) global() bool {
	return a.chosen != nil && a.chosen.global
}

// takesGlobal is the commands that work on a manifest, and so on the global one
// when told: exec is not among them, since nothing of the global manifest is
// in a project's environment, nor is what decides a project's typed names.
func takesGlobal(command string) bool {
	return slices.Contains([]string{
		"init", "add", "remove", "update", "lock", "outdated", "verify", "install", "list", "show", "which", "path",
		"locations",
	}, command)
}

// flagSet is the flags every command of a name takes, before its own.
func (a App) flagSet(command string) *flag.FlagSet {
	set := flag.NewFlagSet(command, flag.ContinueOnError)
	set.SetOutput(io.Discard)

	if a.chosen != nil && takesGlobal(command) {
		set.BoolVar(&a.chosen.global, "global", false, "work on the root's global manifest")
	}

	return set
}

// flags parses a command's arguments, and returns those that are not flags.
func (a App) flags(command string, arguments []string, define func(*flag.FlagSet)) ([]string, error) {
	set := a.flagSet(command)

	if define != nil {
		define(set)
	}

	if err := set.Parse(arguments); err != nil {
		return nil, errUsage
	}

	return set.Args(), nil
}

func (a App) version(arguments []string) error {
	if rest, err := a.flags("version", arguments, nil); err != nil || len(rest) != 0 {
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
	// github is where GitHub's API answers.
	github string
}

// locate reads hermetic's settings and finds the project, and touches nothing.
func (a App) locate() (root.Settings, project.Project, error) {
	settings, err := root.Read(a.Environ, a.Platform)
	if err != nil {
		return root.Settings{}, project.Project{}, err
	}

	found, err := a.find(settings)
	if err != nil {
		return root.Settings{}, project.Project{}, err
	}

	if err := found.Manifest.CheckHermetic(a.Version); err != nil {
		return root.Settings{}, project.Project{}, err
	}

	return settings, found, nil
}

// find is the project a command works on: the root's global manifest when the
// command line says so, whatever the working directory and the environment
// name, and otherwise the project of the working directory, or the one the
// environment names.
func (a App) find(settings root.Settings) (project.Project, error) {
	if a.global() {
		return project.Global(settings.Root.Config())
	}

	return project.Find(a.Dir, settings.Project)
}

// open is the project with the root's store; offline is what the command line
// asked, besides what the environment says.
func (a App) open(offline bool) (session, error) {
	settings, found, err := a.locate()
	if err != nil {
		return session{}, err
	}

	settings.Offline = settings.Offline || offline

	reached, err := a.reach(settings)
	if err != nil {
		return session{}, err
	}

	reached.project = found
	// Whatever the project fetches is held to what it says of each host.
	reached.fetch = reached.fetch.For(fetch.LevelsOf(found.Manifest.GivenUp()))

	return reached, nil
}

// reach is a session with no project: the root's store and the network as the
// settings allow it.
func (a App) reach(settings root.Settings) (session, error) {
	held, err := store.Open(store.Places{
		Trees: settings.Root.Store(), Blobs: settings.Root.Downloads(),
	}, store.Limits{})
	if err != nil {
		return session{}, err
	}

	api := a.GitHub
	if api == "" {
		api = github.API
	}

	credentials := map[string]string{}

	// The token goes to the API's host, and to no host an answer of the API
	// names.
	if parsed, parseErr := url.Parse(api); parseErr == nil && settings.GitHubToken != "" {
		credentials[parsed.Host] = settings.GitHubToken
	}

	client, err := fetch.New(fetch.Options{Offline: settings.Offline, Roots: a.Roots, Credentials: credentials})
	if err != nil {
		return session{}, err
	}

	return session{settings: settings, store: held, fetch: client, github: api}, nil
}

// resolver is what writes a lock: the store, the network, and a verifier whose
// trust root is kept in the root and refreshed unless offline.
func (a App) resolver(opened session) resolve.Resolver {
	trust := verify.Trust{
		Root: a.TrustRoot, GitHub: a.GitHubTrustRoot, Dir: opened.settings.Root.Trust(), Now: a.Now,
	}

	if !opened.settings.Offline {
		// The trust root is the root's, read the same way for every project: no
		// manifest settles for less with the hosts that serve it.
		trust.Client = opened.fetch.For(nil).HTTP()
	}

	return resolve.Resolver{
		Store: opened.store, Fetch: opened.fetch, Report: a.report, Now: a.Now,
		GitHub: github.Client{Fetch: opened.fetch, API: opened.github, Web: a.GitHubWeb},
		Verify: &verify.Verifier{Trust: trust},
	}
}

// offlineFlag defines the flag every command that may reach the network takes.
func offlineFlag(set *flag.FlagSet, offline *bool) {
	set.BoolVar(offline, "offline", false, "make any network access an error")
}

func (a App) report(line string) {
	fmt.Fprintln(a.Stderr, drawn.Line(line))
}

// sayf writes to standard output a text in a format of hermetic's own, where no
// text it holds ends its line or its column: a path, a version a forge
// publishes, a variable of the caller's are not hermetic's words.
func (a App) sayf(format string, held ...any) {
	fmt.Fprint(a.Stdout, drawn.Sprintf(format, held...))
}

func (a App) lock(ctx context.Context, arguments []string) error {
	offline := false

	rest, err := a.flags("lock", arguments, func(set *flag.FlagSet) { offlineFlag(set, &offline) })
	if err != nil || len(rest) != 0 {
		return errUsage
	}

	opened, err := a.open(offline)
	if err != nil {
		return err
	}

	// One writer of the lock at a time: a second waits, then finds what the first
	// resolved and fetches nothing again.
	done, err := writing(ctx, opened.settings.Root.Writing(opened.project.Repository, opened.project.Dir))
	if err != nil {
		return err
	}

	defer done()

	// Each manifest of the project has its own lock, resolved for itself: what
	// the project includes first, then its own.
	for _, unit := range opened.project.Units {
		within, _ := opened.project.In(unit.Include)

		// A frozen file's lock comes with it: one that is not its manifest's
		// is for whatever keeps the two to put right.
		if unit.Frozen {
			if err := unit.Settled(); err != nil {
				return fmt.Errorf("%s is frozen, and its lock is not written here: %w", unit.Include, err)
			}

			continue
		}

		lock, err := relocked(ctx, a.resolver(opened), within, unit.Manifest, resolve.Allowed{})
		if err != nil {
			return within.Named(err)
		}

		if err = replace(within.LockPath(), lock.Render()); err != nil {
			return err
		}
	}

	return nil
}

// writing waits for the lock on the file at path, creating it, and returns what
// gives the lock back.
func writing(ctx context.Context, path string) (func(), error) {
	if err := os.MkdirAll(filepath.Dir(path), stateDirectoryMode); err != nil {
		return nil, fmt.Errorf("lock the project: %w", err)
	}

	// #nosec G304 -- a path under hermetic's root, of hermetic's own making.
	file, err := xos.OpenFile(path, os.O_RDONLY|os.O_CREATE, stateFileMode)
	if err == nil {
		err = file.Close()
	}

	if err != nil {
		return nil, fmt.Errorf("lock the project: %w", err)
	}

	held, err := flock.Exclusive(ctx, path)
	if err != nil {
		return nil, fmt.Errorf("lock the project: %w", err)
	}

	return func() {
		_ = held.Unlock()
	}, nil
}

// relocked is a manifest's lock, resolved against the lock the project has:
// what that one still resolves is kept, and every file it names is held to the
// digest it has there.
func relocked(
	ctx context.Context,
	resolver resolve.Resolver,
	within project.Project,
	wanted manifest.Manifest,
	allowed resolve.Allowed,
) (lockfile.Lock, error) {
	previous, err := previousLock(within)
	if err != nil {
		return lockfile.Lock{}, err
	}

	return resolver.Lock(ctx, wanted, previous, allowed)
}

// previousLock is the lock the project has. An absent one resolves nothing, and
// locking writes it anew. One that cannot be read is an error: taken for none,
// it would hold no file to its digest, and say nothing of it.
func previousLock(within project.Project) (lockfile.Lock, error) {
	content, err := textfile.Read(within.LockPath())
	if errors.Is(err, fs.ErrNotExist) {
		return lockfile.Lock{}, nil
	}

	if err == nil {
		var previous lockfile.Lock

		if previous, err = lockfile.Parse(content); err == nil {
			return previous, nil
		}
	}

	return lockfile.Lock{}, fmt.Errorf(
		"%s: %w; to lock from nothing, holding no file to the digest it had, remove it", within.LockPath(), err,
	)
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
	// The lock is a file of the project, read like any of its sources; what is
	// in the root is its principal's alone.
	lockMode           = 0o644
	stateFileMode      = 0o600
	stateDirectoryMode = 0o700
)

// tools makes the project ready for this host: the store holds every tool of
// it.
func (a App) tools(ctx context.Context, opened session) error {
	lock, err := opened.project.Lock()
	if err != nil {
		return err
	}

	host, err := platform.Host()
	if err != nil {
		return err
	}

	_, err = a.preparer(opened).Tools(ctx, opened.project, lock, host)

	return err
}

func (a App) preparer(opened session) prepare.Preparer {
	return prepare.Preparer{
		Root: opened.settings.Root, Store: opened.store, Fetch: opened.fetch,
		Report: a.report, Self: a.Executable, Launcher: a.shipped(),
	}
}

// environment is the project's tools directory for a command about to run: the
// store holds what the project's variables refer to, and a tool nothing names
// yet is fetched when its name is first called.
func (a App) environment(ctx context.Context, opened session) (string, error) {
	lock, err := opened.project.Lock()
	if err != nil {
		return "", err
	}

	host, err := platform.Host()
	if err != nil {
		return "", err
	}

	return a.preparer(opened).Environment(ctx, opened.project, lock, host, opened.project.Manifest.Referred())
}

// places is where each package the project's variables refer to is, in a
// project made ready for this host.
func places(opened session) (map[string]string, error) {
	referred := opened.project.Manifest.Referred()
	if len(referred) == 0 {
		return map[string]string{}, nil
	}

	lock, err := opened.project.Lock()
	if err != nil {
		return nil, err
	}

	host, err := platform.Host()
	if err != nil {
		return nil, err
	}

	places := make(map[string]string, len(referred))

	for _, name := range referred {
		if places[name], err = place(opened.store, lock, host, name); err != nil {
			return nil, err
		}
	}

	return places, nil
}

func (a App) install(ctx context.Context, arguments []string) error {
	offline := false

	rest, err := a.flags("install", arguments, func(set *flag.FlagSet) { offlineFlag(set, &offline) })
	if err != nil || len(rest) != 0 {
		return errUsage
	}

	opened, err := a.open(offline)
	if err != nil {
		return err
	}

	return a.tools(ctx, opened)
}

func (a App) exec(ctx context.Context, arguments []string) error {
	explain, offline := false, false

	command, err := a.flags("exec", arguments, func(set *flag.FlagSet) {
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

	rules, err := a.rules(ctx, opened)
	if err != nil {
		return err
	}

	sealed := seal.Environment(rules, a.Environ, runtime.GOOS)

	// Explaining runs nothing, and makes nothing for it to write to.
	if !explain {
		if _, err := makeLocations(opened); err != nil {
			return err
		}
	}

	if explain {
		for _, variable := range sealed {
			// What the caller passes may be a secret, and this output is kept in
			// logs.
			if variable.Layer.FromCaller() {
				a.sayf("%s (value not shown)\t%s\n", variable.Name, variable.Layer)

				continue
			}

			a.sayf("%s=%s\t%s\n", variable.Name, variable.Value, variable.Layer)
		}

		return nil
	}

	return run.Command(command, seal.Strings(sealed))
}
