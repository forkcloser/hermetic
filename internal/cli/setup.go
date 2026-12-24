package cli

import (
	"bytes"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"

	xos "go.farcloser.world/xos"

	"github.com/forkcloser/hermetic/internal/drawn"
	"github.com/forkcloser/hermetic/internal/index"
	"github.com/forkcloser/hermetic/internal/project"
	"github.com/forkcloser/hermetic/internal/root"
	"github.com/forkcloser/hermetic/internal/store"
)

// ErrUnhealthy is the error for a root doctor found something wrong in.
var ErrUnhealthy = errors.New("the root needs repair")

// setupCommand is what repairs what doctor finds of the launcher and the links.
const setupCommand = "hermetic setup"

// setup makes a root ready for typed names: it installs the launcher that
// ships beside this hermetic, makes every link of the links directory one to
// it again, and links the names of the global manifest's tools. An
// installation runs it after it replaced hermetic: a link on Windows keeps the
// launcher it was made from.
func (a App) setup(arguments []string) error {
	if rest, err := a.flags("setup", arguments, nil); err != nil || len(rest) != 0 {
		return errUsage
	}

	settings, err := root.Read(a.Environ, a.Platform)
	if err != nil {
		return err
	}

	names, err := linkedNames(settings.Root.Links())
	if err != nil {
		return err
	}

	// A global manifest that cannot be read is said, once the links that need
	// nothing of it are made.
	global, unread := project.Global(settings.Root.Config())

	switch {
	case unread == nil:
		names = append(names, typed(global)...)
	case errors.Is(unread, project.ErrNoGlobal):
		unread = nil
	}

	slices.Sort(names)

	failed := append(a.link(settings.Root, slices.Compact(names)), sweep(settings.Root.Links())...)

	for _, each := range failed {
		fmt.Fprintf(a.Stderr, "error: %v\n", drawn.Error(each))
	}

	if len(failed) > 0 {
		return fmt.Errorf("%w: %d of them", ErrLinks, len(failed))
	}

	fmt.Fprintln(a.Stdout, settings.Root.Links())
	a.offPath(settings.Root.Links())

	return unread
}

// check is one thing doctor looked at.
type check struct {
	// What is what was looked at.
	What string `json:"what"`
	// Wrong is what is wrong with it, and empty when nothing is.
	Wrong string `json:"wrong,omitempty"`
	// Repair is the command that puts it right, when one does.
	Repair string `json:"repair,omitempty"`
}

// line is the check as doctor writes it: one line, whatever an error it
// reports says.
func (c check) line() string {
	what, wrong := drawn.Line(c.What), drawn.Line(c.Wrong)

	switch {
	case c.Wrong == "":
		return "ok\t" + what
	case c.Repair == "":
		return "wrong\t" + what + ": " + wrong
	default:
		return "wrong\t" + what + ": " + wrong + "; to repair: " + c.Repair
	}
}

type doctorReport struct {
	Schema int     `json:"schema"`
	Checks []check `json:"checks"`
}

// doctor looks at what a typed name depends on in this root, repairs nothing,
// and says what is wrong with each thing and what repairs it.
func (a App) doctor(arguments []string) error {
	asJSON := false

	rest, err := a.flags("doctor", arguments, func(set *flag.FlagSet) { jsonFlag(set, &asJSON) })
	if err != nil || len(rest) != 0 {
		return errUsage
	}

	settings, err := root.Read(a.Environ, a.Platform)
	if err != nil {
		return err
	}

	kept := settings.Root
	report := doctorReport{Schema: reportSchema}
	report.Checks = append(report.Checks, a.launcherCheck(kept), a.pointerCheck(kept), a.pathCheck(kept))
	report.Checks = append(report.Checks, linkChecks(kept)...)
	report.Checks = append(report.Checks, unfinishedChecks(kept)...)
	report.Checks = append(report.Checks, storeCheck(kept), globalCheck(kept))

	lines := make([]string, 0, len(report.Checks))
	wrong := 0

	for _, each := range report.Checks {
		lines = append(lines, each.line())

		if each.Wrong != "" {
			wrong++
		}
	}

	if err := a.write(asJSON, report, lines...); err != nil {
		return err
	}

	if wrong > 0 {
		return fmt.Errorf("%w: %d of %d checks", ErrUnhealthy, wrong, len(report.Checks))
	}

	return nil
}

// installedLauncher is where the root keeps its launcher.
func installedLauncher(kept root.Root) string {
	file := launcherName
	if runtime.GOOS == windows {
		file += windowsExe
	}

	return filepath.Join(kept.Launcher(), file)
}

// launcherCheck is whether the root's launcher is the one that ships beside
// this hermetic.
func (a App) launcherCheck(kept root.Root) check {
	looked := check{What: "the launcher, " + installedLauncher(kept), Repair: setupCommand}

	shipped := a.shipped()
	if shipped == "" {
		looked.Wrong, looked.Repair = "no launcher ships beside this hermetic", ""

		return looked
	}

	want, err := xos.ReadFile(shipped) // #nosec G304 -- the launcher installed beside this executable.
	if err != nil {
		looked.Wrong, looked.Repair = err.Error(), ""

		return looked
	}

	got, err := xos.ReadFile(installedLauncher(kept)) // #nosec G304 -- the launcher of the root.

	switch {
	case errors.Is(err, os.ErrNotExist):
		looked.Wrong = "it is not installed"
	case err != nil:
		looked.Wrong = err.Error()
	case !bytes.Equal(want, got):
		looked.Wrong = "it is not the one that ships beside this hermetic, " + shipped
	case !runnable(installedLauncher(kept)):
		looked.Wrong = fmt.Sprintf("its mode is not %#o, as setup writes it: it may run no name", executableMode)
	}

	return looked
}

// pointerCheck is whether the launcher is told of this root and this
// hermetic.
func (a App) pointerCheck(kept root.Root) check {
	looked := check{What: "what the launcher knows of the root, " + kept.LauncherRoot(), Repair: setupCommand}

	found, err := index.ReadRoot(kept.LauncherRoot())
	if err != nil {
		looked.Wrong = err.Error()

		return looked
	}

	home, _ := kept.Home()
	self, _ := filepath.EvalSymlinks(a.Executable)

	switch {
	case found.Home != home || found.State != kept.State() || found.Links != kept.Links():
		looked.Wrong = "it names another root"
	case found.Hermetic != self:
		looked.Wrong = "it names another hermetic, " + found.Hermetic
	case found.Global != project.GlobalManifestPath(kept.Config()):
		looked.Wrong = "it does not say where the global manifest is"
	}

	return looked
}

// pathCheck is whether the caller's PATH holds the links directory.
func (a App) pathCheck(kept root.Root) check {
	looked := check{What: "the links directory, " + kept.Links() + ", on PATH"}

	if !onPath(a.Environ, kept.Links()) {
		looked.Wrong = "it is not there, and no name typed reaches hermetic"
	}

	return looked
}

// onPath is whether a caller's PATH holds a directory, as a shell that looks a
// name up would find: under the name the system gives the variable, and
// however an entry writes the directory.
func onPath(environ []string, dir string) bool {
	there, err := os.Stat(dir)
	exists := err == nil

	for _, entry := range environ {
		name, value, _ := strings.Cut(entry, "=")
		if !sameText(name, "PATH") {
			continue
		}

		for _, each := range filepath.SplitList(value) {
			// An empty entry is the working directory, whatever it is then.
			if each == "" {
				continue
			}

			if sameText(filepath.Clean(each), filepath.Clean(dir)) {
				return true
			}

			if found, err := os.Stat(each); exists && err == nil && os.SameFile(there, found) {
				return true
			}
		}
	}

	return false
}

// sameText compares a variable's name, or a path written twice, as the system
// does: Windows ignores the case of both.
func sameText(a, b string) bool {
	if runtime.GOOS == windows {
		return strings.EqualFold(a, b)
	}

	return a == b
}

// linkChecks is whether each link leads to the root's launcher, as one check
// when they all do.
func linkChecks(kept root.Root) []check {
	names, err := linkedNames(kept.Links())
	if err != nil {
		return []check{{What: "the links", Wrong: err.Error()}}
	}

	var left []check

	for _, name := range names {
		if !leads(installedLauncher(kept), filepath.Join(kept.Links(), name)) {
			left = append(left, check{
				What: "the link " + name, Wrong: "it is not the root's launcher", Repair: setupCommand,
			})
		}
	}

	if len(left) > 0 {
		return left
	}

	return []check{{What: fmt.Sprintf("the links, %d of them", len(names))}}
}

// unfinished is the links of a directory that were made aside and never became
// their names: those of a process that is gone, which a command stopped while it
// linked leaves. One of a process still there is a link being made, and what
// has the name of one and is no link is somebody's.
func unfinished(dir string) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}

	if err != nil {
		return nil, fmt.Errorf("read the links directory: %w", err)
	}

	var left []string

	for _, entry := range entries {
		found := asidePattern.FindStringSubmatch(entry.Name())
		if found == nil || !isLink(entry) {
			continue
		}

		if pid, err := strconv.ParseInt(found[1], 10, 32); err == nil && gone(int(pid)) {
			left = append(left, entry.Name())
		}
	}

	return left, nil
}

// sweep removes the unfinished links of a directory, and returns what failed.
func sweep(dir string) []error {
	left, err := unfinished(dir)
	if err != nil {
		return []error{err}
	}

	var failed []error

	for _, name := range left {
		if err := os.Remove(filepath.Join(dir, name)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			failed = append(failed, fmt.Errorf("remove an unfinished link: %w", err))
		}
	}

	return failed
}

// unfinishedChecks is a check for each unfinished link, and none when there is
// none: what it finds wrong is a file, not a name.
func unfinishedChecks(kept root.Root) []check {
	left, err := unfinished(kept.Links())
	if err != nil {
		return []check{{What: "the links", Wrong: err.Error()}}
	}

	found := make([]check, 0, len(left))

	for _, name := range left {
		found = append(found, check{
			What:   "the unfinished link " + filepath.Join(kept.Links(), name),
			Wrong:  "a command was stopped while it made it, and it is no name",
			Repair: setupCommand,
		})
	}

	return found
}

// storeCheck is whether what is there of the store is one. It opens none: that
// makes the store, and doctor makes nothing.
func storeCheck(kept root.Root) check {
	looked := check{What: "the store, " + kept.Store()}

	if err := store.Check(store.Places{
		Trees: kept.Store(), Blobs: kept.Downloads(), Verified: kept.Verified(),
	}); err != nil {
		looked.Wrong = err.Error()
	}

	return looked
}

// globalCheck is whether the global manifest reads, when there is one, and
// each name of its tools is linked.
func globalCheck(kept root.Root) check {
	looked := check{What: "the global manifest, " + project.GlobalManifestPath(kept.Config())}

	global, err := project.Global(kept.Config())

	switch {
	case errors.Is(err, project.ErrNoGlobal):
		looked.What = "no global manifest"

		return looked
	case err != nil:
		looked.Wrong = err.Error()

		return looked
	}

	linked, err := linkedNames(kept.Links())
	if err != nil {
		looked.Wrong = err.Error()

		return looked
	}

	var missing []string

	for _, name := range typed(global) {
		if !slices.Contains(linked, name) {
			missing = append(missing, name)
		}
	}

	if len(missing) > 0 {
		looked.Wrong, looked.Repair = "not linked: "+strings.Join(missing, ", "), setupCommand
	}

	return looked
}
