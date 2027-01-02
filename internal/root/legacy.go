package root

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
)

// ErrLegacy is the error for a root in a directory that holds the files of the
// hermetic that came before this one. The two share no file, and a directory
// they both wrote to is neither's.
var ErrLegacy = errors.New("the directory holds an earlier hermetic")

// legacyFiles are files only the earlier hermetic kept at the top of its root.
func legacyFiles() []string {
	return []string{"hermetic.yaml", "aqua-checksums.json"}
}

// refuseLegacy fails when any directory of the root is an earlier hermetic's.
//
// It names the directory and no command that removes it: one file name is all
// that says whose it is, and a variable set by mistake names any directory.
func (r Root) refuseLegacy() error {
	dirs := []string{r.config, r.data, r.state, r.cache}
	slices.Sort(dirs)

	for _, dir := range slices.Compact(dirs) {
		for _, name := range legacyFiles() {
			if _, err := os.Lstat(filepath.Join(dir, name)); err == nil {
				return fmt.Errorf("%w: %s has its %s, and hermetic uses no directory it wrote to; "+
					"move that directory away, or name another root with %s", ErrLegacy, dir, name, HomeVariable)
			}
		}
	}

	return nil
}
