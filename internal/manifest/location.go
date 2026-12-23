package manifest

import (
	"fmt"
	"maps"
	"path"
	"regexp"
	"slices"
	"strings"

	"github.com/forkcloser/hermetic/internal/location"
)

// Where a location may be: under the project, under what the root keeps for
// the project's repository, or under what it keeps for every project.
const (
	statePlaceholder  = "{state}"
	sharedPlaceholder = "{shared}"
	locationPrefix    = "{location:"
)

// A reference to a location: {location:<name>}.
var locationReference = regexp.MustCompile(`^\{location:([a-z0-9][a-z0-9._+-]*)\}$`)

// Roots is the directories a manifest's locations are under, for one project.
type Roots struct {
	// Project is the project's directory.
	Project string
	// State is what the root keeps for the project's repository, whatever
	// working tree it is used from: it outlives a clean of the working tree.
	State string
	// Shared is what the root keeps for every project.
	Shared string
}

// checkLocations checks the directories the project names for its tools to
// write to: each is under one of the three roots, since a directory anywhere
// else is one nothing here answers for, and none can be read as another.
func checkLocations(locations map[string]string) error {
	for _, name := range slices.Sorted(maps.Keys(locations)) {
		where := "locations." + name

		if !toolName.MatchString(name) {
			return fmt.Errorf("%w: %s: %q is not a location's name", ErrInvalid, where, name)
		}

		root, under, found := strings.Cut(locations[name], "/")

		switch {
		case !found || !slices.Contains([]string{projectPlaceholder, statePlaceholder, sharedPlaceholder}, root):
			return fmt.Errorf("%w: %s = %q is not under %s/, %s/ or %s/",
				ErrInvalid, where, locations[name], projectPlaceholder, statePlaceholder, sharedPlaceholder)
		case under == "" || under == "." || strings.ContainsAny(under, `{}\:;`) || path.Clean(under) != under ||
			under == ".." || strings.HasPrefix(under, "../"):
			return fmt.Errorf("%w: %s = %q is not a directory under %s", ErrInvalid, where, locations[name], root)
		case root == projectPlaceholder && ownDirectory(under):
			return fmt.Errorf(
				"%w: %s = %q is where the project's manifest and lock are, not a place for its tools to write to",
				ErrInvalid,
				where,
				locations[name],
			)
		}
	}

	return nil
}

// ownDirectory is whether a path under a project is the directory of its
// manifest, or in it: in any case, since a volume may ignore it.
func ownDirectory(under string) bool {
	first, _, _ := strings.Cut(under, "/")

	return strings.EqualFold(first, Directory)
}

// Places is where each location of the manifest is, by name, given the roots
// of one project.
func (m Manifest) Places(roots Roots) map[string]location.Location {
	bases := map[string]string{
		projectPlaceholder: roots.Project, statePlaceholder: roots.State, sharedPlaceholder: roots.Shared,
	}

	places := make(map[string]location.Location, len(m.Locations))

	for name, written := range m.Locations {
		root, under, _ := strings.Cut(written, "/")
		places[name] = location.Location{Root: bases[root], Under: under}
	}

	return places
}
