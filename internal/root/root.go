// Package root reads hermetic's own variables and names every path under the one
// directory hermetic reads and writes for a principal.
//
// Nothing else in hermetic reads a HERMETIC_ variable or builds a path under the
// root: a second principal is one variable, and a sandbox is one rule.
package root

import (
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"github.com/forkcloser/hermetic/internal/digest"
)

// The variables hermetic reads. Any other name starting with [Prefix] is refused.
const (
	// Prefix starts the name of every variable that is hermetic's.
	Prefix = "HERMETIC_"
	// HomeVariable names the root.
	HomeVariable = Prefix + "HOME"
	// ProjectVariable names the project of a process outright, whatever its
	// working directory.
	ProjectVariable = Prefix + "PROJECT"
	// OfflineVariable, set to "1", turns any network access into an error.
	OfflineVariable = Prefix + "OFFLINE"
)

var (
	// ErrUnknownVariable is the error for a HERMETIC_ variable hermetic does not
	// read: a misspelt name must fail, not be ignored.
	ErrUnknownVariable = errors.New("not a variable hermetic reads")
	// ErrValue is the error for a variable hermetic reads whose value it cannot
	// use.
	ErrValue = errors.New("unusable value")
)

// Settings is what the environment says to hermetic.
type Settings struct {
	// Root is the directory named by [HomeVariable].
	Root Root
	// Project is the directory named by [ProjectVariable], or empty.
	Project string
	// Offline is whether [OfflineVariable] is set.
	Offline bool
}

// Read takes hermetic's settings from an environment, in the form of
// [os.Environ]. It fails on a HERMETIC_ variable it does not know, on a value it
// cannot use, and when the root is not named.
func Read(environ []string) (Settings, error) {
	var (
		settings Settings
		home     string
	)

	for _, entry := range environ {
		name, value, _ := strings.Cut(entry, "=")
		if !strings.HasPrefix(name, Prefix) {
			continue
		}

		switch name {
		case HomeVariable:
			home = value
		case ProjectVariable:
			if !filepath.IsAbs(value) {
				return Settings{}, fmt.Errorf("%w: %s=%q is not an absolute path", ErrValue, name, value)
			}

			settings.Project = filepath.Clean(value)
		case OfflineVariable:
			switch value {
			case "1":
				settings.Offline = true
			case "0", "":
			default:
				return Settings{}, fmt.Errorf("%w: %s=%q is neither 1 nor 0", ErrValue, name, value)
			}
		default:
			return Settings{}, fmt.Errorf("%w: %s (hermetic reads %s)", ErrUnknownVariable, name, known())
		}
	}

	if !filepath.IsAbs(home) {
		return Settings{}, fmt.Errorf(
			"%w: %s=%q is not an absolute path; it names hermetic's root",
			ErrValue,
			HomeVariable,
			home,
		)
	}

	settings.Root = Root{dir: filepath.Clean(home)}

	return settings, nil
}

func known() string {
	names := []string{HomeVariable, ProjectVariable, OfflineVariable}
	slices.Sort(names)

	return strings.Join(names, ", ")
}

// Root is the directory holding everything hermetic reads or writes for one
// principal. The zero value is no root; [Read] makes one.
type Root struct {
	dir string
}

// Dir is the root itself.
func (r Root) Dir() string {
	return r.dir
}

// Store is where packages are kept, by digest. It is the part of the root a CI
// cache may hold.
func (r Root) Store() string {
	return filepath.Join(r.dir, "store")
}

// Verified is where the store records which of its entries this root checked
// itself. It is outside [Root.Store] so that restoring a cached store brings no
// such record with it.
func (r Root) Verified() string {
	return filepath.Join(r.dir, "verified")
}

// Checkout is the directory holding what hermetic prepared for one working tree:
// repository is the directory its approval is bound to, checkout the project
// directory. Both are named by a digest of their path, which no project chooses.
func (r Root) Checkout(repository, checkout string) string {
	return filepath.Join(r.dir, "projects", key(repository), "checkouts", key(checkout))
}

func key(path string) string {
	return digest.Of([]byte(path)).Hex()
}
