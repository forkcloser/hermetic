package cli

import (
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/forkcloser/hermetic/internal/locate"
	"github.com/forkcloser/hermetic/internal/manifest"
	"github.com/forkcloser/hermetic/internal/platform"
	"github.com/forkcloser/hermetic/internal/root"
)

// ErrProject is the error for a project started where there is one already.
var ErrProject = errors.New("there is a project here already")

// projectDirectoryMode is the mode of the directory a manifest is in: a
// directory of the working tree, read like any of the project's sources.
const projectDirectoryMode = 0o755

// start makes a directory a project: a manifest that names the platforms the
// project is used on, and no tool. The directory is the working directory, or
// the one the environment names as the project.
func (a App) start(arguments []string) error {
	var listed string

	rest, err := flags("init", arguments, func(set *flag.FlagSet) { set.StringVar(&listed, "platforms", "", "") })
	if err != nil || len(rest) != 0 {
		return errUsage
	}

	content, err := started(listed)
	if err != nil {
		return err
	}

	settings, err := root.Read(a.Environ, a.Platform)
	if err != nil {
		return err
	}

	dir, err := a.unclaimed(settings.Project)
	if err != nil {
		return err
	}

	repository, err := locate.Repository(dir)
	if err != nil {
		return err
	}

	done, err := writing(settings.Root.Writing(repository, dir))
	if err != nil {
		return err
	}

	defer done()

	path := locate.ManifestPath(dir)

	// Looked at again under the lock: another init may have written it since.
	if _, err = os.Lstat(path); !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("%w: %s", ErrProject, path)
	}

	// #nosec G301 -- a directory of the working tree, read like the project's sources.
	if err = os.MkdirAll(filepath.Dir(path), projectDirectoryMode); err != nil {
		return fmt.Errorf("write %s: %w", path, err)
	}

	if err = replace(path, content); err != nil {
		return err
	}

	fmt.Fprintf(a.Stdout, "%s\n", path)

	return nil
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

// started is the manifest of a project that has no tool yet, for the platforms
// listed, separated by commas.
func started(listed string) ([]byte, error) {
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

	quoted := []string{}

	for name := range strings.SplitSeq(listed, ",") {
		parsed, err := platform.Parse(strings.TrimSpace(name))
		if err != nil {
			return nil, fmt.Errorf("%w: --platforms: %w", errUsage, err)
		}

		quoted = append(quoted, strconv.Quote(parsed.String()))
	}

	content := []byte(
		"schema = " + strconv.Itoa(manifest.Schema) + "\nplatforms = [" + strings.Join(quoted, ", ") + "]\n",
	)

	// What init writes is read as any manifest is: a platform listed twice is
	// refused here, before a file says it.
	if _, err := manifest.Parse(content); err != nil {
		return nil, fmt.Errorf("%w: --platforms: %w", errUsage, err)
	}

	return content, nil
}
