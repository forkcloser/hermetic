package manifest

import (
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
)

const (
	pathPrefix = "{path:"
	// unpackNone keeps a file as the one file of its tree.
	unpackNone = "none"
)

// A reference to where a package is: {path:<name>}.
var pathReference = regexp.MustCompile(`^\{path:([a-z0-9][a-z0-9._+-]*)\}$`)

// artifact is an artifact's entry as TOML holds it.
type artifact struct {
	Source       string            `toml:"source"`
	Version      string            `toml:"version"`
	Tag          string            `toml:"tag"`
	Extract      bool              `toml:"extract"`
	OptOut       map[string]string `toml:"opt-out"`
	Authenticity authenticity      `toml:"authenticity"`
	Versions     versions          `toml:"versions"`
}

// archives maps what an archive's name ends with to how it is unpacked.
func archives() map[string]string {
	return map[string]string{
		".tar.gz": "tar.gz", ".tgz": "tar.gz", ".tar.xz": "tar.xz", ".tar.bz2": "tar.bz2",
		".tar.zst": "tar.zst", ".zip": "zip",
	}
}

// unpackOf is how an artifact's file becomes a tree: kept as it is, or unpacked
// as its name says. An archive whose name says nothing hermetic reads is not
// known.
func unpackOf(entry artifact) (string, bool) {
	if !entry.Extract {
		return unpackNone, true
	}

	for suffix, format := range archives() {
		if strings.HasSuffix(strings.ToLower(entry.Source), suffix) {
			return format, true
		}
	}

	return "", false
}

// checkArtifact checks one artifact's entry. An artifact is a file the project
// uses and hermetic never runs: the same one on every platform, kept as it is
// or unpacked, and held to the same evidence as a tool.
func checkArtifact(name string, entry artifact) (Tool, error) {
	table := "artifacts." + name

	invalid := func(format string, args ...any) error {
		return fmt.Errorf("%w: %s: %s", ErrInvalid, table, fmt.Sprintf(format, args...))
	}

	versioned := strings.Contains(entry.Source, versionPlaceholder) ||
		strings.Contains(entry.Source, majorPlaceholder) || strings.Contains(entry.Source, tagPlaceholder)

	switch {
	case !toolName.MatchString(name):
		return Tool{}, fmt.Errorf("%w: %q is not an artifact's name", ErrInvalid, name)
	case !strings.HasPrefix(entry.Source, "https://"):
		return Tool{}, invalid("source = %q is not an https URL", entry.Source)
	case entry.Version != "" && !version.MatchString(entry.Version):
		return Tool{}, invalid("version = %q is not a version", entry.Version)
	case entry.Version == "" && (versioned || entry.Tag != ""):
		return Tool{}, invalid("source or tag writes a version, and the entry has none")
	case entry.Versions.GitHubTags != "" && !repositoryName.MatchString(entry.Versions.GitHubTags):
		return Tool{}, invalid("versions.github-tags = %q is not owner/repository", entry.Versions.GitHubTags)
	}

	for _, protection := range PlatformProtections() {
		if _, said := entry.OptOut[protection]; said {
			return Tool{}, invalid("opt-out.%s is what a tool gives up for a platform that runs it: "+
				"an artifact is never run", protection)
		}
	}

	// The tag is empty or written with the version alone: no placeholder is
	// refused in an empty one.
	err := errors.Join(
		checkPlaceholders(table+".source", entry.Source, versionPlaceholder, majorPlaceholder, tagPlaceholder),
		checkPlaceholders(table+".tag", entry.Tag, versionPlaceholder),
		checkOptOuts(table, entry.OptOut),
	)
	if err != nil {
		return Tool{}, err
	}

	unpack, known := unpackOf(entry)
	if !known {
		return Tool{}, invalid("extract is set, and source does not end as an archive hermetic unpacks (%s)",
			strings.Join(slices.Sorted(maps.Keys(archives())), ", "))
	}

	evidence, err := checkAuthenticity(table, entry.Authenticity)
	if err != nil {
		return Tool{}, err
	}

	checked := Tool{
		Source: entry.Source, Version: entry.Version, Tag: entry.Tag, Unpack: unpack,
		OptOut: entry.OptOut, Authenticity: evidence, Versions: Versions(entry.Versions),
	}

	if err := checkMajor(table, checked.Version, checked.written()...); err != nil {
		return Tool{}, err
	}

	if _, givenUp := entry.OptOut[OptOutAuthenticity]; givenUp && len(checked.Evidence()) > 0 {
		return Tool{}, invalid("authenticity names evidence, and opt-out.%s gives it up: one or the other",
			OptOutAuthenticity)
	}

	return checked, nil
}

// checkReferences checks the values the project sets: each refers to nothing
// but the project's directory, its own locations and where its own packages
// are.
func (m Manifest) checkReferences() error {
	// What a variable refers to may be an include's, which is read after this
	// manifest: [Manifest.Merge] checks the references of one that includes.
	if len(m.Includes) > 0 {
		return nil
	}

	return m.references()
}

// references refuses a variable that refers to a package or a location the
// manifest has not.
func (m Manifest) references() error {
	for _, name := range slices.Sorted(maps.Keys(m.Env)) {
		value := m.Env[name]

		for _, found := range placeholder.FindAllString(value, -1) {
			if err := m.refers(name, found); err != nil {
				return err
			}
		}

		if rest := placeholder.ReplaceAllString(value, ""); strings.ContainsAny(rest, "{}") {
			return fmt.Errorf("%w: env.%s = %q holds a brace that is not a placeholder", ErrInvalid, name, value)
		}
	}

	return nil
}

// refers refuses a placeholder of a variable's value that is not the project's
// directory, a location of the manifest or where one of its packages is.
func (m Manifest) refers(variable, found string) error {
	if found == projectPlaceholder {
		return nil
	}

	if location := locationReference.FindStringSubmatch(found); location != nil {
		if _, named := m.Locations[location[1]]; !named {
			return fmt.Errorf("%w: env.%s: %s names no location of the manifest", ErrInvalid, variable, found)
		}

		return nil
	}

	referred := pathReference.FindStringSubmatch(found)

	switch {
	case referred == nil:
		return fmt.Errorf("%w: env.%s: %s is not a placeholder here (%s, %s<package>}, %s<location>})",
			ErrInvalid, variable, found, projectPlaceholder, pathPrefix, locationPrefix)
	case !m.has(referred[1]):
		return fmt.Errorf("%w: env.%s: %s names no tool and no artifact of the manifest",
			ErrInvalid, variable, found)
	}

	return nil
}

func (m Manifest) has(name string) bool {
	_, tool := m.Tools[name]
	_, kept := m.Artifacts[name]

	return tool || kept
}

// Referred is the packages whose place the project's variables refer to, in
// order.
func (m Manifest) Referred() []string {
	var names []string

	for _, value := range m.Env {
		for _, found := range placeholder.FindAllString(value, -1) {
			if referred := pathReference.FindStringSubmatch(found); referred != nil {
				names = append(names, referred[1])
			}
		}
	}

	slices.Sort(names)

	return slices.Compact(names)
}
