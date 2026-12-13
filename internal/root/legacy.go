package root

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
)

// ErrLegacy is the error for a root in a directory that holds the files of the
// hermetic that came before this one. The two share no file, and a directory
// they both wrote to is neither's.
var ErrLegacy = errors.New("the directory holds an earlier hermetic")

// legacyFiles are files only the earlier hermetic kept at the top of its root.
func legacyFiles() []string {
	return []string{"hermetic.yaml", "aqua-checksums.json"}
}

// refuseLegacy fails when any directory of the root is an earlier hermetic's,
// and says how to remove it.
func (r Root) refuseLegacy() error {
	dirs := []string{r.config, r.data, r.state, r.cache}
	slices.Sort(dirs)

	for _, dir := range slices.Compact(dirs) {
		for _, name := range legacyFiles() {
			if _, err := os.Lstat(filepath.Join(dir, name)); err == nil {
				return fmt.Errorf("%w: %s has its %s; to remove it: %s", ErrLegacy, dir, name, removal(dir))
			}
		}
	}

	return nil
}

// removal is the command that removes a directory and all it holds, quoted for
// the shell of this system.
func removal(dir string) string {
	if runtime.GOOS == "windows" {
		return "Remove-Item -Recurse -Force '" + strings.ReplaceAll(dir, "'", "''") + "'"
	}

	return "rm -Rf '" + strings.ReplaceAll(dir, "'", `'\''`) + "'"
}
