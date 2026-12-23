package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/forkcloser/hermetic/internal/locate"
	"github.com/forkcloser/hermetic/internal/manifest"
	"github.com/forkcloser/hermetic/internal/platform"
	"github.com/forkcloser/hermetic/internal/project"
	"github.com/forkcloser/hermetic/internal/root"
)

var (
	// ErrProject is the error for a project started where there is one already.
	ErrProject = errors.New("there is a project here already")
	// ErrGlobal is the error for a global manifest started in a root that has
	// one.
	ErrGlobal = errors.New("the root has a global manifest already")
)

// projectDirectoryMode is the mode of the directory a manifest is in: a
// directory of the working tree, read like any of the project's sources.
const projectDirectoryMode = 0o755

// start makes a directory a project: a manifest that names the platforms the
// project is used on, and no tool. The directory is the working directory, or
// the one the environment names as the project.
func (a App) start(ctx context.Context, arguments []string) error {
	listed, profile := "", systemDefault

	rest, err := a.flags("init", arguments, func(set *flag.FlagSet) {
		set.StringVar(&listed, "platforms", "", "")
		set.StringVar(&profile, "system", systemDefault, "")
	})
	if err != nil || len(rest) != 0 {
		return errUsage
	}

	content, err := started(listed, profile)
	if err != nil {
		return err
	}

	settings, err := root.Read(a.Environ, a.Platform)
	if err != nil {
		return err
	}

	path, dir, err := a.starting(settings)
	if err != nil {
		return err
	}

	// The lock on its writing is named after what the manifest is bound to: a
	// project's repository, and for the global manifest the root's own
	// directory.
	repository := dir

	if !a.global() {
		if repository, err = locate.Repository(dir); err != nil {
			return err
		}
	}

	done, err := writing(ctx, settings.Root.Writing(repository, dir))
	if err != nil {
		return err
	}

	defer done()

	// Looked at again under the lock: another init may have written it since.
	if _, err = os.Lstat(path); !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("%w: %s", a.started(), path)
	}

	// The root's own directory is its principal's alone; a project's is a
	// directory of the working tree, read like the project's sources.
	mode := os.FileMode(projectDirectoryMode)
	if a.global() {
		mode = stateDirectoryMode
	}

	if err = os.MkdirAll(filepath.Dir(path), mode); err != nil {
		return fmt.Errorf("write %s: %w", path, err)
	}

	if err = replace(path, content); err != nil {
		return err
	}

	fmt.Fprintf(a.Stdout, "%s\n", path)

	return nil
}

// started is the error for a manifest that is there already.
func (a App) started() error {
	if a.global() {
		return ErrGlobal
	}

	return ErrProject
}

// starting is the manifest init is about to write, which is not there yet, and
// the directory it makes a project of: the root's own for its global manifest.
func (a App) starting(settings root.Settings) (path, dir string, err error) {
	if a.global() {
		dir = settings.Root.Config()
		path = project.GlobalManifestPath(dir)

		if _, err = os.Lstat(path); !errors.Is(err, fs.ErrNotExist) {
			return "", "", fmt.Errorf("%w: %s", ErrGlobal, path)
		}

		return path, dir, nil
	}

	if dir, err = a.unclaimed(settings.Project); err != nil {
		return "", "", err
	}

	return locate.ManifestPath(dir), dir, nil
}

// unclaimed is the directory a project is started in, which is in no project
// yet. A directory the environment names is taken as it is; the working
// directory is refused when a manifest above it, in its repository, already
// makes it a project's.
func (a App) unclaimed(named string) (string, error) {
	dir := named

	if dir == "" {
		if above, err := locate.Nearest(a.Dir); err == nil {
			return "", fmt.Errorf("%w: %s", ErrProject, locate.ManifestPath(above))
		}

		dir = a.Dir
	}

	dir, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return "", fmt.Errorf("start a project: %w", err)
	}

	if _, err = os.Lstat(locate.ManifestPath(dir)); !errors.Is(err, fs.ErrNotExist) {
		return "", fmt.Errorf("%w: %s", ErrProject, locate.ManifestPath(dir))
	}

	return dir, nil
}

// What init writes besides the platforms: the programs of the host a project
// runs by name, and the hosts it settles for less than the hybrid key exchange
// with.
const (
	// systemDefault is a shell, the text tools a script takes for granted, git,
	// and on macOS what signs and packages; and GitHub's hosts that have no
	// hybrid key exchange, each held to the most it has.
	systemDefault = "default"
	// systemNone is none: the project runs what it pins and nothing else, and
	// settles for less with no host.
	systemNone = "none"
)

// settledHosts is the manifest's tables for the hosts a project takes a
// release from that have no hybrid key exchange, each held to the most it has:
// where GitHub serves the attestations it does not answer itself, which has a
// long curve; GitHub's own and its API's, which have none. The hosts that
// serve the files have a hybrid, and are not named.
func settledHosts(profile string) string {
	if profile != systemDefault {
		return ""
	}

	const (
		long  = `it has no hybrid key exchange`
		short = `it has neither a hybrid key exchange nor a long curve`
	)

	return "\n[opt-out." + manifest.OptOutTLSClassical + "]\n" +
		`"tmaproduction.blob.core.windows.net" = "` + long + "\"\n" +
		"\n[opt-out." + manifest.OptOutTLSLegacy + "]\n" +
		`"api.github.com" = "` + short + "\"\n" + `"github.com" = "` + short + "\"\n"
}

// hostPrograms is the default set, by operating system: the files as the
// system itself installs them. Windows has none: its shell and its git are
// tools a project pins.
func hostPrograms() map[string][]string {
	common := []string{
		`awk = "/usr/bin/awk"`, `bash = "/bin/bash"`, `cmp = "/usr/bin/cmp"`, `diff = "/usr/bin/diff"`,
		`git = "/usr/bin/git"`, `grep = "/usr/bin/grep"`, `sed = "/usr/bin/sed"`, `sh = "/bin/sh"`,
	}

	return map[string][]string{
		"linux": common,
		"darwin": slices.Sorted(slices.Values(slices.Concat(common, []string{
			`codesign = "/usr/bin/codesign"`, `ditto = "/usr/bin/ditto"`, `security = "/usr/bin/security"`,
			`xcode-select = "/usr/bin/xcode-select"`, `xcrun = "/usr/bin/xcrun"`,
		}))),
	}
}

// hostTables is the manifest's tables for a set of programs of the host, one
// for each of the operating systems that has some.
func hostTables(profile string, systems []string) string {
	var tables strings.Builder

	if profile != systemDefault {
		return ""
	}

	for _, system := range slices.Sorted(slices.Values(systems)) {
		if programs := hostPrograms()[system]; len(programs) > 0 {
			tables.WriteString("\n[system." + system + "]\n" + strings.Join(programs, "\n") + "\n")
		}
	}

	return tables.String()
}

// started is the manifest of a project that has no tool yet, for the platforms
// listed, separated by commas, with a set of programs of the host to run by
// name.
func started(listed, profile string) ([]byte, error) {
	if profile != systemDefault && profile != systemNone {
		return nil, fmt.Errorf("%w: --system is %s or %s", errUsage, systemDefault, systemNone)
	}

	if listed == "" {
		known := make([]string, 0, len(platform.All()))
		for _, each := range platform.All() {
			known = append(known, each.String())
		}

		return nil, fmt.Errorf(
			"%w: init takes --platforms, the platforms the project is used on, separated by commas (known: %s)",
			errUsage, strings.Join(known, ", "),
		)
	}

	var quoted, systems []string

	for name := range strings.SplitSeq(listed, ",") {
		parsed, err := platform.Parse(strings.TrimSpace(name))
		if err != nil {
			return nil, fmt.Errorf("%w: --platforms: %w", errUsage, err)
		}

		quoted = append(quoted, strconv.Quote(parsed.String()))

		if !slices.Contains(systems, parsed.OS()) {
			systems = append(systems, parsed.OS())
		}
	}

	content := []byte("schema = " + strconv.Itoa(manifest.Schema) + "\nplatforms = [" +
		strings.Join(quoted, ", ") + "]\n" + settledHosts(profile) + hostTables(profile, systems))

	// What init writes is read as any manifest is: a platform listed twice is
	// refused here, before a file says it.
	if _, err := manifest.Parse(content); err != nil {
		return nil, fmt.Errorf("%w: --platforms: %w", errUsage, err)
	}

	return content, nil
}
