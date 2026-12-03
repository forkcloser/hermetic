package manifest

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"github.com/forkcloser/hermetic/internal/platform"
)

// The placeholders a value may hold. There is no other syntax in braces, and no
// way to write a brace that is not one.
const (
	projectPlaceholder = "{project}"
	versionPlaceholder = "{version}"
	osPlaceholder      = "{os}"
	archPlaceholder    = "{arch}"
)

// assetPlaceholders is what a tool's source and the paths it provides may hold.
func assetPlaceholders() []string {
	return []string{versionPlaceholder, osPlaceholder, archPlaceholder}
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

// Environment is the variables the project sets, for a project in the directory
// project.
func (m Manifest) Environment(project string) map[string]string {
	set := make(map[string]string, len(m.Env))
	for name, value := range m.Env {
		set[name] = strings.ReplaceAll(value, projectPlaceholder, project)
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

// Asset is where the tool's file is for a platform, and where each name it
// provides is in the tree that file unpacks to.
func (t Tool) Asset(target platform.Platform) (string, map[string]string) {
	expand := strings.NewReplacer(
		versionPlaceholder, t.Version,
		osPlaceholder, named(t.OS, target.OS()),
		archPlaceholder, named(t.Arch, target.Arch()),
	)

	provides := make(map[string]string, len(t.Provides))
	for name, where := range t.Provides {
		provides[name] = expand.Replace(where)
	}

	return expand.Replace(t.Source), provides
}

// named is the publisher's name for what hermetic calls ours.
func named(names map[string]string, ours string) string {
	if theirs, renamed := names[ours]; renamed {
		return theirs
	}

	return ours
}
