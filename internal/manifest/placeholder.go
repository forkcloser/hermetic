package manifest

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"
)

// The placeholders a value may hold. There is no other syntax in braces, and no
// way to write a brace that is not one.
const (
	projectPlaceholder = "{project}"
	versionPlaceholder = "{version}"
	majorPlaceholder   = "{major}"
	osPlaceholder      = "{os}"
	archPlaceholder    = "{arch}"
	tagPlaceholder     = "{tag}"
	extPlaceholder     = "{ext}"
	exePlaceholder     = "{exe}"
)

// assetPlaceholders is what a tool's source and the paths it provides may hold.
func assetPlaceholders() []string {
	return []string{
		versionPlaceholder, majorPlaceholder, tagPlaceholder,
		osPlaceholder, archPlaceholder, extPlaceholder, exePlaceholder,
	}
}

// major is a version's first number: what stands before its first dot, when that
// is digits alone.
func major(version string) (string, bool) {
	first, _, _ := strings.Cut(version, ".")
	if first == "" || strings.Trim(first, "0123456789") != "" {
		return "", false
	}

	return first, true
}

// checkMajor refuses values that write {major} for a version that begins with no
// number: the placeholder would stand for nothing.
func checkMajor(table, version string, written ...string) error {
	if _, numbered := major(version); numbered {
		return nil
	}

	for _, value := range written {
		if strings.Contains(value, majorPlaceholder) {
			return fmt.Errorf("%w: %s writes %s, and version = %q begins with no number",
				ErrInvalid, table, majorPlaceholder, version)
		}
	}

	return nil
}

// checkPlaceholders refuses a value holding braces that are not one of allowed;
// where names the value in the error.
func checkPlaceholders(where, value string, allowed ...string) error {
	for _, found := range placeholder.FindAllString(value, -1) {
		if !slices.Contains(allowed, found) {
			return fmt.Errorf(
				"%w: %s: %s is not a placeholder here (%s)",
				ErrInvalid,
				where,
				found,
				strings.Join(allowed, ", "),
			)
		}
	}

	if rest := placeholder.ReplaceAllString(value, ""); strings.ContainsAny(rest, "{}") {
		return fmt.Errorf("%w: %s = %q holds a brace that is not a placeholder", ErrInvalid, where, value)
	}

	return nil
}

// Environment is the variables the project sets, for a project whose locations
// are under roots and whose packages are at places: one for each name of
// [Manifest.Referred].
func (m Manifest) Environment(roots Roots, places map[string]string) map[string]string {
	pairs := []string{projectPlaceholder, roots.Project}
	for name, where := range places {
		pairs = append(pairs, pathPrefix+name+"}", where)
	}

	for name, where := range m.Places(roots) {
		pairs = append(pairs, locationPrefix+name+"}", where.Dir())
	}

	expand := strings.NewReplacer(pairs...)

	set := make(map[string]string, len(m.Env))
	for name, value := range m.Env {
		set[name] = expand.Replace(value)
	}

	return set
}

// Paths is the directories the project adds to PATH, for a project in the
// directory project, in the manifest's order.
func (m Manifest) Paths(project string) []string {
	added := make([]string, len(m.Path))

	for i, entry := range m.Path {
		added[i] = filepath.Join(project, filepath.FromSlash(strings.TrimPrefix(entry, projectPlaceholder+"/")))
	}

	return added
}

// named is the publisher's name for what hermetic calls ours.
func named(names map[string]string, ours string) string {
	if theirs, renamed := names[ours]; renamed {
		return theirs
	}

	return ours
}
