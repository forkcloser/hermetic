package cli

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	filesystem "go.farcloser.world/filesystem"
	xos "go.farcloser.world/xos"

	"github.com/forkcloser/hermetic/internal/approval"
	"github.com/forkcloser/hermetic/internal/drawn"
	hostconfig "github.com/forkcloser/hermetic/internal/host"
	"github.com/forkcloser/hermetic/internal/index"
	"github.com/forkcloser/hermetic/internal/locate"
	"github.com/forkcloser/hermetic/internal/location"
	"github.com/forkcloser/hermetic/internal/lockfile"
	"github.com/forkcloser/hermetic/internal/manifest"
	"github.com/forkcloser/hermetic/internal/platform"
	"github.com/forkcloser/hermetic/internal/project"
	"github.com/forkcloser/hermetic/internal/root"
	"github.com/forkcloser/hermetic/internal/run"
	"github.com/forkcloser/hermetic/internal/seal"
	"github.com/forkcloser/hermetic/internal/textfile"
)

// ErrLinks is the error for names that were allowed and could not be linked.
var ErrLinks = errors.New("allowed, and not every name could be linked")

const (
	launcherName = "hermetic-launch"
	// windows is Windows as the Go toolchain names it.
	windows = "windows"
	// windowsExe is what the name of a program's file ends with on Windows.
	windowsExe     = ".exe"
	executableMode = 0o700
	recordMode     = 0o600
)

// names is every name the manifest's tools are run by, and every program of
// this host it runs by name, sorted.
func names(from manifest.Manifest) []string {
	provided := append(slices.Collect(maps.Keys(from.System[runtime.GOOS])), toolNames(from)...)

	slices.Sort(provided)

	return slices.Compact(provided)
}

// toolNames is every name the manifest's tools are run by, sorted: the names
// an entry gives, and those its table for any platform gives there. A name is
// the project's on every host: where the host's file has no program for it,
// it is a command not found, never the next program of that name on PATH.
func toolNames(from manifest.Manifest) []string {
	var provided []string

	for _, entry := range from.Tools {
		provided = append(provided, slices.Collect(maps.Keys(entry.Provides))...)

		for _, differs := range entry.Platform {
			provided = append(provided, slices.Collect(maps.Keys(differs.Provides))...)
		}
	}

	slices.Sort(provided)

	return slices.Compact(provided)
}

// typed is the names of a project that are run when typed. A project's are
// all of its names. The global manifest's are its tools' alone: a program of
// the host is named there for what its tools call, and typed where no project
// is, it stays the caller's own, in the caller's environment. That holds for a
// name a tool has on another platform and the host's program has on this one.
func typed(within project.Project) []string {
	if !within.Global {
		return names(within.Manifest)
	}

	return slices.DeleteFunc(toolNames(within.Manifest), func(name string) bool {
		for program := range within.Manifest.System[runtime.GOOS] {
			if strings.EqualFold(program, name) {
				return true
			}
		}

		return false
	})
}

// decided is what a manifest decides for whoever types one of its names, as the
// lines allow shows before it records anything.
func decided(from manifest.Manifest) []string {
	lines := slices.Concat(described("tool", from.Tools), described("artifact", from.Artifacts))

	for _, system := range slices.Sorted(maps.Keys(from.System)) {
		for _, name := range slices.Sorted(maps.Keys(from.System[system])) {
			said := fmt.Sprintf("on %s, %s runs the host's %s, which nothing vouches for",
				system, name, from.System[system][name])
			if from.Optional[system][name] {
				said += "; on a host without it the name is not found"
			}

			lines = append(lines, said)
		}
	}

	for _, host := range slices.Sorted(maps.Keys(from.Hosts)) {
		lines = append(
			lines,
			fmt.Sprintf("with %s, gives up %s: %s", host, from.Hosts[host].GivesUp, from.Hosts[host].Why),
		)
	}

	for _, name := range slices.Sorted(maps.Keys(from.Env)) {
		lines = append(lines, fmt.Sprintf("sets %s=%s", name, from.Env[name]))
	}

	for _, name := range from.PassEnv {
		lines = append(lines, "passes the caller's "+name)
	}

	for _, dir := range from.Path {
		lines = append(lines, "adds to PATH "+dir)
	}

	for _, name := range slices.Sorted(maps.Keys(from.Locations)) {
		lines = append(lines, fmt.Sprintf("has its tools write to %s (%s)", from.Locations[name], name))
	}

	return lines
}

// described is each package of a kind: where it is from, what it runs as, what
// it gives up, and whom its evidence must be from.
func described(kind string, entries map[string]manifest.Tool) []string {
	var lines []string

	for _, name := range slices.Sorted(maps.Keys(entries)) {
		entry := entries[name]
		said := summarise(name, entry, lockfile.Tool{}, nil)

		lines = append(lines, fmt.Sprintf("%s %s %s", kind, name, entry.Version), "    from "+entry.Source)

		if provided := slices.Sorted(maps.Keys(entry.Provides)); len(provided) > 0 {
			lines = append(lines, "    runs as "+strings.Join(provided, ", "))
		}

		lines = append(lines, differing(entry)...)

		if entry.Unsealed != "" {
			lines = append(lines, "    runs in your own environment when typed, not sealed: "+entry.Unsealed)
		}

		for _, each := range said.GivesUp {
			lines = append(lines, fmt.Sprintf("    gives up %s: %s", each.what(), each.Reason))
		}

		for _, each := range said.Trusts {
			lines = append(lines, "    "+each.line())
		}

		if len(said.Trusts) == 0 {
			lines = append(lines, "    vouched for by its digest alone")
		}
	}

	return lines
}

// differing is what an entry's tables for single platforms say in place of the
// entry: where the file is from there, and what it runs as. They are decided
// by the manifest as the entry's own lines are, and approved with them.
func differing(entry manifest.Tool) []string {
	var lines []string

	for _, target := range slices.SortedFunc(maps.Keys(entry.Platform), func(a, b platform.Platform) int {
		return cmp.Compare(a.String(), b.String())
	}) {
		differs := entry.Platform[target]

		if differs.Source != "" {
			lines = append(lines, fmt.Sprintf("    on %s, from %s", target, differs.Source))
		}

		if provided := slices.Sorted(maps.Keys(differs.Provides)); len(provided) > 0 {
			lines = append(lines, fmt.Sprintf("    on %s, runs as %s", target, strings.Join(provided, ", ")))
		}
	}

	return lines
}

// allow records that the project's manifest may decide what its names run when
// typed, and links those names.
func (a App) allow(arguments []string) error {
	if rest, err := a.flags("allow", arguments, nil); err != nil || len(rest) != 0 {
		return errUsage
	}

	settings, found, err := a.locate()
	if err != nil {
		return err
	}

	for _, line := range decided(found.Manifest) {
		fmt.Fprintln(a.Stdout, line)
	}

	record, err := approval.Of(found.Manifest).Encode()
	if err != nil {
		return err
	}

	if err := write(settings.Root.Approval(found.Repository, found.Within), record, recordMode); err != nil {
		return err
	}

	a.sayf("allowed: %s, for every working tree of %s\n", found.Dir, found.Repository)

	failed := a.link(settings.Root, names(found.Manifest))
	if len(failed) == 0 {
		a.offPath(settings.Root.Links())

		return nil
	}

	// The approval stands: what could not be linked is said, each by name.
	for _, each := range failed {
		fmt.Fprintf(a.Stderr, "error: %v\n", drawn.Error(each))
	}

	return fmt.Errorf("%w: %d of them; hermetic exec runs them all the same", ErrLinks, len(failed))
}

// offPath says where the links are when the caller's PATH does not hold them.
func (a App) offPath(links string) {
	if !onPath(a.Environ, links) {
		fmt.Fprint(a.Stderr, drawn.Sprintf("the names are linked in %s, which is not on PATH\n", links))
	}
}

// link installs the launcher in the root and links each name to it, and returns
// what failed.
func (a App) link(kept root.Root, provided []string) []error {
	launcher, err := a.launcher(kept)
	if err != nil {
		return []error{err}
	}

	if err := os.MkdirAll(kept.Links(), stateDirectoryMode); err != nil {
		return []error{fmt.Errorf("make the links directory: %w", err)}
	}

	var failed []error

	for _, name := range provided {
		if err := linkName(launcher, filepath.Join(kept.Links(), name)); err != nil {
			failed = append(failed, fmt.Errorf("link %s: %w", name, err))
		}
	}

	return failed
}

// launcher puts the launcher that ships beside this hermetic into the root, with
// the file that tells it which root that is, and returns where it is.
func (a App) launcher(kept root.Root) (string, error) {
	if a.Executable == "" {
		return "", fmt.Errorf("install the launcher: %w: this hermetic does not know its own file", os.ErrNotExist)
	}

	self, err := filepath.EvalSymlinks(a.Executable)
	if err != nil {
		return "", fmt.Errorf("install the launcher: %w", err)
	}

	installed := installedLauncher(kept)
	shipped := filepath.Join(filepath.Dir(self), filepath.Base(installed))

	content, err := xos.ReadFile(shipped) // #nosec G304 -- the launcher installed beside this executable.
	if err != nil {
		return "", fmt.Errorf("install the launcher, which ships beside hermetic: %w", err)
	}

	// A launcher that is the one shipped stays the file it is: on Windows each
	// link is held to that file, and would be made again for every other. One
	// that lost a program's mode is not it, whatever its bytes.
	held, err := xos.ReadFile(installed) // #nosec G304 -- the launcher of the root.
	if err != nil || !bytes.Equal(held, content) || !runnable(installed) {
		if err = write(installed, content, executableMode); err != nil {
			return "", err
		}
	}

	home, _ := kept.Home()

	pointer, err := index.Root{
		Home: home, State: kept.State(), Links: kept.Links(), Hermetic: self,
		Global: project.GlobalManifestPath(kept.Config()),
	}.Encode()
	if err != nil {
		return "", err
	}

	return installed, write(kept.LauncherRoot(), pointer, recordMode)
}

// write replaces a file of the root, making its directory.
func write(path string, content []byte, mode os.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(path), stateDirectoryMode); err != nil {
		return fmt.Errorf("write %s: %w", path, err)
	}

	if err := filesystem.WriteFile(path, content, mode); err != nil {
		return fmt.Errorf("write %s: %w", path, err)
	}

	return nil
}

// disallow forgets that the project was allowed: its names stand aside again.
func (a App) disallow(arguments []string) error {
	if rest, err := a.flags("disallow", arguments, nil); err != nil || len(rest) != 0 {
		return errUsage
	}

	settings, found, err := a.locate()
	if err != nil {
		return err
	}

	// The links stay: another project may provide the same names, and a link
	// whose project is not allowed runs what comes next on PATH.
	forgotten := os.Remove(settings.Root.Approval(found.Repository, found.Within))
	if forgotten != nil && !errors.Is(forgotten, os.ErrNotExist) {
		return fmt.Errorf("forget the approval: %w", forgotten)
	}

	a.sayf("no longer allowed: %s, in any working tree of %s\n", found.Dir, found.Repository)

	return nil
}

// rules is what decides the project's sealed environment on this host, once the
// project is ready for it.
func (a App) rules(ctx context.Context, opened session) (seal.Rules, error) {
	configured, err := hostconfig.Read(a.read, opened.settings.Root.HostConfiguration())
	if err != nil {
		return seal.Rules{}, err
	}

	tools, err := a.environment(ctx, opened)
	if err != nil {
		return seal.Rules{}, err
	}

	referred, err := places(opened)
	if err != nil {
		return seal.Rules{}, err
	}

	// With no one directory to name, a command that calls hermetic finds the
	// root as this process did: by the platform's own variables, which pass.
	home, _ := opened.settings.Root.Home()

	return seal.Rules{
		Tools:   tools,
		Path:    opened.project.Manifest.Paths(opened.project.Dir),
		Host:    configured.PassEnv,
		Pass:    opened.project.Manifest.PassEnv,
		Set:     opened.project.Manifest.Environment(roots(opened), referred),
		Home:    home,
		Project: itsProject(opened.project),
		Offline: opened.settings.Offline,
	}, nil
}

// roots is the directories the locations of the session's project are under.
func roots(opened session) manifest.Roots {
	return manifest.Roots{
		Project: opened.project.Dir,
		State:   opened.settings.Root.ProjectState(opened.project.Repository),
		Shared:  opened.settings.Root.Shared(),
	}
}

// makeLocations makes the directories the project names for its tools to
// write to, and returns them, in the order of their names.
func makeLocations(opened session) ([]location.Location, error) {
	places := opened.project.Manifest.Places(roots(opened))
	made := make([]location.Location, 0, len(places))

	for _, name := range slices.Sorted(maps.Keys(places)) {
		if err := places[name].Make(); err != nil {
			return nil, fmt.Errorf("the location %s: %w", name, err)
		}

		made = append(made, places[name])
	}

	return made, nil
}

// itsProject is the directory a sealed environment names as its project: the
// project's, and none for the global manifest, which no directory names.
func itsProject(of project.Project) string {
	if of.Global {
		return ""
	}

	return of.Dir
}

// held is a file a project is decided from, as an entry of the launcher names
// it: by the bytes this run reads it as.
func (a App) held(path string) index.Input {
	content, err := a.read(path)

	return index.Held(path, content, err)
}

// included is what the manifests a project includes, and their locks, hold.
// They are known only once the project is read: it is read here for their
// names, and what an entry is computed from is read after that.
func (a App) included() ([]index.Input, error) {
	_, named, err := a.locate()
	if err != nil {
		return nil, err
	}

	var inputs []index.Input

	for _, unit := range named.Units {
		if unit.Include != "" {
			inputs = append(inputs, a.held(unit.ManifestPath), a.held(unit.LockPath))
		}
	}

	// A program the host may lack runs from the day the host has its file, and
	// is not found from the day it does not: the file is what an entry holds.
	for _, name := range slices.Sorted(maps.Keys(named.Manifest.Optional[runtime.GOOS])) {
		inputs = append(inputs, index.Look(named.Manifest.System[runtime.GOOS][name]))
	}

	return inputs, nil
}

// launch is what a launcher asks when it has nothing current to replay: run a
// name as the project of this directory provides it, when the project is allowed
// to, and as the next command of that name otherwise. It leaves the launcher
// what it needs to answer the next call itself.
//
// The launcher says which links directory the name was called through
// (--after): the next command is what follows that directory on PATH. It is
// not always this root's: a caller that names another root than the link's is
// answered by the root it names, whose own links directory may not be on its
// PATH at all, and searching after that one would find the same link again.
func (a App) launch(ctx context.Context, arguments []string) error {
	if len(arguments) >= 4 && arguments[0] == "--in" && arguments[3] == "--" {
		return a.fetched(ctx, arguments[1], append([]string{arguments[2]}, arguments[4:]...))
	}

	links, command, err := called(arguments)
	if err != nil {
		return err
	}

	name := command[0]

	settings, err := root.Read(a.Environ, a.Platform)
	if err != nil {
		return err
	}

	// Asked by hand, with no directory said: this root's.
	links = cmp.Or(links, settings.Root.Links())

	// Each file is read once from here on, and an entry names the bytes it was
	// computed from: it is stale as soon as a file holds anything else, and a
	// file that changes while this runs cannot give an entry that names one
	// state of it and replays another.
	a.chosen.once = &textfile.Snapshot{}

	inputs, err := a.inputs(settings)
	if errors.Is(err, locate.ErrNone) && settings.Project == "" {
		return a.outside(ctx, settings, links, command)
	}

	if err != nil {
		return a.unread(ctx, settings, links, command, err)
	}

	opened, err := a.open(false)
	if err != nil {
		return err
	}

	where, err := index.Path(settings.Root.State(), opened.project.Repository, opened.project.Dir, name)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrUnknown, err)
	}

	provided := names(opened.project.Manifest)
	refused := a.allowed(settings.Root, opened.project)

	spelling, mine := spelled(provided, name)

	// The project's spelling is for its own tool alone: what comes next on
	// PATH is started as it was called, by hermetic as by the launcher after.
	if refused == nil && mine {
		return a.sealed(
			ctx,
			opened,
			append([]string{spelling}, command[1:]...),
			inputs,
			filepath.Dir(where),
			provided,
		)
	}

	// Said at each call, by hermetic now and by the launcher from then on: a
	// name that ran something else without a word would pass for the project's.
	says := ""

	if refused != nil && mine {
		// One line, at each call: the launcher writes it as it is.
		says = drawn.Line(fmt.Sprintf(
			"hermetic: %s: %v, so its names run as they do outside it; to see what it decides and allow it: hermetic allow",
			opened.project.Dir,
			refused,
		))

		fmt.Fprintln(a.Stderr, says)
	}

	if err := record(where, index.Entry{Inputs: inputs, Through: true, Says: says, Name: name}); err != nil {
		return err
	}

	return a.outside(ctx, settings, links, command)
}

// called reads what a launcher asks for a name: the links directory the name
// was called through, when it says one, and the command.
func called(arguments []string) (links string, command []string, err error) {
	if len(arguments) >= 2 && arguments[0] == "--after" {
		links, arguments = arguments[1], arguments[2:]
	}

	if len(arguments) < 2 || arguments[1] != "--" {
		return "", nil, errUsage
	}

	return links, append([]string{arguments[0]}, arguments[2:]...), nil
}

// outside runs a name no project runs here: as the root's global manifest
// provides it, sealed as a project's is, and as the next command of that name
// after the links directory it was called through when it does not. The global
// manifest is the root's own, and nobody allows it: who can write it can write
// an approval too.
func (a App) outside(ctx context.Context, settings root.Settings, links string, command []string) error {
	// A process that names its project sees that project alone: nothing of
	// the global manifest is in a sealed environment, which always names one.
	if settings.Project != "" {
		return a.next(links, command)
	}

	dir, err := filepath.EvalSymlinks(settings.Root.Config())
	if err != nil {
		return a.next(links, command)
	}

	// From here the command is one on the global manifest, for whatever reads
	// which manifest it works on.
	a.chosen.global = true

	global := project.Project{Dir: dir, Global: true}

	// The bytes the project is then read from ([App.launch]).
	inputs := []index.Input{
		a.held(global.ManifestPath()),
		a.held(global.LockPath()),
		a.held(settings.Root.HostConfiguration()),
	}

	included, err := a.included()
	if errors.Is(err, project.ErrNoGlobal) {
		return a.next(links, command)
	}

	if err != nil {
		return err
	}

	opened, err := a.open(false)
	if err != nil {
		return err
	}

	where, err := index.Path(settings.Root.State(), opened.project.Repository, opened.project.Dir, command[0])
	if err != nil {
		return fmt.Errorf("%w: %w", ErrUnknown, err)
	}

	provided := typed(opened.project)

	if spelling, mine := spelled(provided, command[0]); mine {
		return a.sealed(
			ctx,
			opened,
			append([]string{spelling}, command[1:]...),
			append(inputs, included...),
			filepath.Dir(where),
			provided,
		)
	}

	if err := record(
		where,
		index.Entry{Inputs: append(inputs, included...), Through: true, Name: command[0]},
	); err != nil {
		return err
	}

	return a.next(links, command)
}

// spelled is the name the project writes for the one a caller called, which
// may be in another case, and whether the project provides it at all: its
// tool is started under the project's spelling. A name that is not the
// project's is left as it was called.
func spelled(provided []string, called string) (string, bool) {
	if name, mine := index.Called(slices.Values(provided), called); mine {
		return name, true
	}

	return called, false
}

// fetched is what a launcher asks from inside a tools directory, for a name
// whose tool the store does not hold: fetch the tool, as the directory records
// it, and run the command in the caller's environment, which is sealed
// already. No project is read: the directory says all there is to know.
func (a App) fetched(ctx context.Context, tools string, command []string) error {
	settings, err := root.Read(a.Environ, a.Platform)
	if err != nil {
		return err
	}

	reached, err := a.reach(settings)
	if err != nil {
		return err
	}

	file, err := a.preparer(reached).Held(ctx, tools, command[0])
	if err != nil {
		return err
	}

	return run.File(file, byPath(file, command), a.Environ)
}

// shipped is the launcher that ships beside this hermetic, and nothing when
// there is none.
func (a App) shipped() string {
	if a.Executable == "" {
		return ""
	}

	self, err := filepath.EvalSymlinks(a.Executable)
	if err != nil {
		return ""
	}

	file := launcherName
	if runtime.GOOS == windows {
		file += windowsExe
	}

	shipped := filepath.Join(filepath.Dir(self), file)

	if info, err := os.Stat(shipped); err != nil || !info.Mode().IsRegular() {
		return ""
	}

	return shipped
}

// next runs a command as what follows a links directory on the caller's PATH,
// in the caller's own environment: the name is nobody's here.
func (a App) next(links string, command []string) error {
	// What the launcher that asked was told of the name: the files it was
	// handed over to already are not the next command.
	environ := run.Asked(a.Environ)

	file, err := run.After(command[0], links, environ)
	if err != nil {
		return err
	}

	return run.File(file, byPath(file, command), run.Passing(file, environ))
}

// byPath is a command as its file is started for it when the command's name
// is a launcher's on PATH: by a path ([run.Under]).
func byPath(file string, command []string) []string {
	return append([]string{run.Under(file, command[0])}, command[1:]...)
}

// unsealed is the names of a prepared environment that run in the caller's own
// environment when typed: those of a tool that says so.
//
// A name is the tool's that the environment's record gives it to. Another tool
// of the manifest may provide it too, for another platform or under an entry
// that overrides its include, and its word is not this name's.
func unsealed(tools string, from manifest.Manifest) (map[string]bool, error) {
	record, err := index.ReadTools(filepath.Join(filepath.Dir(tools), index.ToolsFile))
	if err != nil {
		return nil, err
	}

	names := make(map[string]bool, len(record.Names))

	for name, runs := range record.Names {
		names[name] = from.Tools[runs.Package].Unsealed != ""
	}

	return names, nil
}

// sealed runs a command the project provides in its sealed environment, or in
// the caller's for a tool that says it runs unsealed, having written, for each
// name the project provides, what a launcher replays.
func (a App) sealed(
	ctx context.Context,
	opened session,
	command []string,
	inputs []index.Input,
	entries string,
	provided []string,
) error {
	rules, err := a.rules(ctx, opened)
	if err != nil {
		return err
	}

	environ := seal.Strings(seal.Environment(rules, a.Environ, runtime.GOOS))

	// Whether a run is offline is its caller's word, each time.
	rules.Offline = false

	made, err := makeLocations(opened)
	if err != nil {
		return err
	}

	open, err := unsealed(rules.Tools, opened.project.Manifest)
	if err != nil {
		return err
	}

	for _, each := range provided {
		if err := record(
			filepath.Join(entries, each),
			index.Entry{Inputs: inputs, Rules: rules, Name: each, Unsealed: open[each], Locations: made},
		); err != nil {
			return err
		}
	}

	if open[command[0]] {
		return run.In(rules.Tools, command, seal.Unsealed(rules, a.Environ, runtime.GOOS))
	}

	return run.Command(command, environ)
}

// unread is what a name runs when the files of its project could not be read,
// with an error: the error for a project that was allowed, and what the name
// runs outside it for one nobody allowed. Nothing is recorded: what would
// replay this is every file the manifest names, and it names none that can be
// read.
func (a App) unread(ctx context.Context, settings root.Settings, links string, command []string, failed error) error {
	// No project where the caller says there is one: that is the caller's own
	// word, HERMETIC_PROJECT, and no tree's.
	if errors.Is(failed, locate.ErrNone) {
		return failed
	}

	says, never := a.neverAllowed(settings, failed)
	if !never {
		return failed
	}

	fmt.Fprintln(a.Stderr, says)

	return a.outside(ctx, settings, links, command)
}

// neverAllowed reports whether the project of this process, whose manifest
// failed to be read with an error, is one no approval is found for, and what is
// said of it then. Until it is allowed a project decides nothing, whatever it
// holds: a manifest that cannot be read would otherwise stop every name hermetic
// links, in any tree somebody else wrote. A project whose approval is found is
// not this one: its names are its own, and what is wrong with its manifest is
// the answer.
func (a App) neverAllowed(settings root.Settings, failed error) (string, bool) {
	dir, err := a.where(settings)
	if err != nil {
		return "", false
	}

	// An approval is of a project of a repository. A tree whose repository
	// cannot be read is none anybody allowed, whatever was allowed of it while
	// it could be: no approval can be looked for, and refusing its names
	// instead would let any tree stop them with a `.git` that leads nowhere.
	repository, within, err := locate.Bound(dir)
	if err != nil {
		// One line, as the launcher writes what it replays.
		return drawn.Line(fmt.Sprintf(
			"hermetic: %s: %v: its repository cannot be read (%v), and an approval is of a project of a repository, "+
				"so its names run as they do outside it",
			dir, approval.ErrNotAllowed, err,
		)), true
	}

	if _, present, err := approval.Read(a.read, settings.Root.Approval(repository, within)); err != nil || present {
		return "", false
	}

	return drawn.Line(fmt.Sprintf(
		"hermetic: %s: %v: nobody allowed it yet, and %v, so its names run as they do outside it",
		dir, approval.ErrNotAllowed, failed,
	)), true
}

// where is the directory of the project of this process, found without reading
// its manifest.
func (a App) where(settings root.Settings) (string, error) {
	dir := settings.Project

	if dir == "" {
		found, err := locate.Nearest(a.Dir)
		if err != nil {
			return "", err
		}

		dir = found
	}

	dir, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return "", fmt.Errorf("%w: %w", project.ErrNone, err)
	}

	return dir, nil
}

// inputs is the files that decide what a name runs in the project of this
// process, as they are now, but for the manifests it includes and their
// locks, which only reading it names.
func (a App) inputs(settings root.Settings) ([]index.Input, error) {
	dir, err := a.where(settings)
	if err != nil {
		return nil, err
	}

	repository, within, err := locate.Bound(dir)
	if err != nil {
		return nil, err
	}

	of := project.Project{Dir: dir}

	inputs := []index.Input{
		a.held(of.ManifestPath()),
		a.held(of.LockPath()),
		a.held(settings.Root.Approval(repository, within)),
		a.held(settings.Root.HostConfiguration()),
	}

	included, err := a.included()
	if err != nil {
		return nil, err
	}

	return append(inputs, included...), nil
}

// allowed is nil when the project's manifest is within what was allowed for
// that project of its repository.
func (a App) allowed(kept root.Root, asked project.Project) error {
	record, present, err := approval.Read(a.read, kept.Approval(asked.Repository, asked.Within))
	if err != nil {
		return err
	}

	if !present {
		return fmt.Errorf("%w: nobody allowed it yet", approval.ErrNotAllowed)
	}

	return record.Covers(asked.Manifest)
}

func record(path string, entry index.Entry) error {
	content, err := entry.Encode()
	if err != nil {
		return err
	}

	return write(path, content, recordMode)
}
