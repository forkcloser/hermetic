package manifest

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/forkcloser/hermetic/internal/platform"
)

const (
	// extDefault is the key of a tool's ext for the operating systems it does
	// not name.
	extDefault = "default"
	windowsOS  = "windows"
	windowsExe = ".exe"
)

// Override is what a tool's entry says differently for one platform. What is
// empty is as the entry says for every platform.
type Override struct {
	// Source is where the platform's file is.
	Source string
	// Unpack is how that file becomes a tree.
	Unpack string
	// Provides maps each name the tool is run by to its path in that tree.
	Provides map[string]string
	// OptOut is the protections given up for the platform, each with its
	// reason.
	OptOut map[string]string
}

// Described is a tool's file for one platform, every placeholder replaced.
type Described struct {
	// URL is where the file is.
	URL string
	// Unpack is how it becomes a tree.
	Unpack string
	// Provides maps each name the tool is run by to its path in the tree.
	Provides map[string]string
}

// override is an [Override] as TOML holds it.
type override struct {
	Source   string            `toml:"source,omitempty"`
	Unpack   string            `toml:"unpack,omitempty"`
	Provides map[string]any    `toml:"provides,omitempty"`
	OptOut   map[string]string `toml:"opt-out,omitempty"`
}

// Release is the publisher's name for the release of the tool's version: its
// tag.
func (t Tool) Release() string {
	if t.Tag == "" {
		return t.Version
	}

	return strings.ReplaceAll(t.Tag, versionPlaceholder, t.Version)
}

// ReleaseName reports whether a tool's entry can say text as the name of a
// release: its version, or its tag once the version is in it.
func ReleaseName(text string) bool {
	return version.MatchString(text)
}

// Asset is the tool's file for a platform.
func (t Tool) Asset(target platform.Platform) Described {
	source, unpack, provides := t.Source, t.Unpack, t.Provides

	if unpack == "" {
		unpack = t.ext(target)
	}

	differs := t.Platform[target]

	if differs.Source != "" {
		source = differs.Source
	}

	if differs.Unpack != "" {
		unpack = differs.Unpack
	}

	if differs.Provides != nil {
		provides = differs.Provides
	}

	expand := strings.NewReplacer(t.expansions(target)...)

	described := Described{
		URL:      expand.Replace(source),
		Unpack:   unpack,
		Provides: make(map[string]string, len(provides)),
	}
	for name, where := range provides {
		described.Provides[name] = expand.Replace(where)
	}

	return described
}

// expansions is each placeholder of a description and what replaces it for a
// platform, in pairs.
func (t Tool) expansions(target platform.Platform) []string {
	exe := ""
	if target.OS() == windowsOS {
		exe = windowsExe
	}

	first, _ := major(t.Version)

	return []string{
		versionPlaceholder, t.Version,
		majorPlaceholder, first,
		tagPlaceholder, t.Release(),
		osPlaceholder, named(t.OS, target.OS()),
		archPlaceholder, named(t.Arch, target.Arch()),
		extPlaceholder, t.ext(target),
		exePlaceholder, exe,
	}
}

// ext is the extension of the tool's file for a platform, or empty when the
// entry names none.
func (t Tool) ext(target platform.Platform) string {
	if named, found := t.Ext[target.OS()]; found {
		return named
	}

	return t.Ext[extDefault]
}

// checkDescription checks the parts of an entry that describe its files beyond
// the first: the tag, the extensions, and what differs by platform.
func checkDescription(table string, entry tool) (map[platform.Platform]Override, error) {
	if entry.Tag != "" {
		if err := checkPlaceholders(table+".tag", entry.Tag, versionPlaceholder); err != nil {
			return nil, err
		}

		if !ReleaseName(strings.ReplaceAll(entry.Tag, versionPlaceholder, entry.Version)) {
			return nil, fmt.Errorf("%w: %s.tag = %q does not name a release", ErrInvalid, table, entry.Tag)
		}
	}

	for system, extension := range entry.Ext {
		switch {
		case system != extDefault && !known("os", system):
			return nil, fmt.Errorf("%w: %s.ext: %q is neither %s nor one of hermetic's names for an operating system",
				ErrInvalid, table, system, extDefault)
		case !publisherName.MatchString(extension):
			return nil, fmt.Errorf("%w: %s.ext.%s = %q cannot be part of a URL", ErrInvalid, table, system, extension)
		}
	}

	overrides := make(map[platform.Platform]Override, len(entry.Platform))

	for name, differs := range entry.Platform {
		target, err := platform.Parse(name)
		if err != nil {
			return nil, fmt.Errorf("%w: %s: %w", ErrInvalid, table+".platform", err)
		}

		overrides[target], err = checkOverride(table+".platform."+name, differs)
		if err != nil {
			return nil, err
		}
	}

	return overrides, nil
}

// checkOverride checks and returns what an entry says differently for one
// platform.
func checkOverride(where string, differs override) (Override, error) {
	switch {
	case differs.Source == "" && differs.Unpack == "" && differs.Provides == nil && len(differs.OptOut) == 0:
		return Override{}, fmt.Errorf("%w: %s says nothing that differs", ErrInvalid, where)
	case differs.Source != "" && !strings.HasPrefix(differs.Source, "https://"):
		return Override{}, fmt.Errorf("%w: %s.source = %q is not an https URL", ErrInvalid, where, differs.Source)
	case differs.Provides != nil && len(differs.Provides) == 0:
		return Override{}, fmt.Errorf("%w: %s.provides names nothing to run", ErrInvalid, where)
	}

	if err := checkPlaceholders(where+".source", differs.Source, assetPlaceholders()...); err != nil {
		return Override{}, err
	}

	if err := checkPattern(where+".source", differs.Source); err != nil {
		return Override{}, err
	}

	for protection, reason := range differs.OptOut {
		switch {
		case !slices.Contains(PlatformProtections(), protection):
			return Override{}, fmt.Errorf("%w: %s.opt-out.%s is not a protection given up for a platform (%s)",
				ErrInvalid, where, protection, strings.Join(PlatformProtections(), ", "))
		case strings.TrimSpace(reason) == "":
			return Override{}, fmt.Errorf("%w: %s.opt-out.%s gives no reason", ErrInvalid, where, protection)
		}
	}

	checked := Override{Source: differs.Source, Unpack: differs.Unpack, OptOut: differs.OptOut}

	// No word on what is provided stays nil: an empty map would provide nothing
	// there, in place of what the entry provides everywhere.
	if differs.Provides == nil {
		return checked, nil
	}

	provides, err := checkProvides(where, differs.Provides)
	checked.Provides = provides

	return checked, err
}

// written is every value of the entry that may hold a placeholder of its files.
func (t Tool) written() []string {
	written := []string{t.Source}
	written = slices.AppendSeq(written, maps.Values(t.Provides))

	for _, differs := range t.Platform {
		written = append(written, differs.Source)
		written = slices.AppendSeq(written, maps.Values(differs.Provides))
	}

	if signed := t.Authenticity.Sigstore; signed != nil {
		written = append(written, signed.Bundle, signed.Checksums)
	}

	if signed := t.Authenticity.Minisign; signed != nil {
		written = append(written, signed.Signature, signed.Checksums)
	}

	if signed := t.Authenticity.OpenPGP; signed != nil {
		written = append(written, signed.Signature, signed.Checksums, signed.Key)
	}

	if signed := t.Authenticity.CMS; signed != nil {
		written = append(written, signed.Signature, signed.Root)

		if signed.Timestamp != nil {
			written = append(written, signed.Timestamp.Root)
		}
	}

	return written
}

// checkExt refuses an entry that writes {ext} and names no extension for it.
func (t Tool) checkExt(table string) error {
	if t.Ext[extDefault] != "" {
		return nil
	}

	for _, value := range t.written() {
		if strings.Contains(value, extPlaceholder) {
			return fmt.Errorf("%w: %s writes %s, and its ext names no default", ErrInvalid, table, extPlaceholder)
		}
	}

	return nil
}

// described is the lines of a [Tool.Decision] for what describes the tool's
// files beyond the first.
func (t Tool) described() []string {
	var lines []string

	if t.Tag != "" {
		lines = append(lines, line("tag", t.Tag))
	}

	for system, extension := range t.Ext {
		lines = append(lines, line("ext."+system, extension))
	}

	for target, differs := range t.Platform {
		prefix := "platform." + target.String() + "."

		if differs.Source != "" {
			lines = append(lines, line(prefix+"source", differs.Source))
		}

		if differs.Unpack != "" {
			lines = append(lines, line(prefix+"unpack", differs.Unpack))
		}

		for name, where := range differs.Provides {
			lines = append(lines, line(prefix+"provides."+name, where))
		}

		// The reason is not part of it, as an entry's opt-out's is not.
		for protection := range differs.OptOut {
			lines = append(lines, line(prefix+"opt-out."+protection, ""))
		}
	}

	return lines
}

// GivenUp is a protection an entry gives up, and the reason it states.
type GivenUp struct {
	Protection string
	// Platform is the platform it is given up for, and empty for one given up
	// for every platform.
	Platform string
	Reason   string
}

// String is the protection, and the platform it is given up for when it is
// one's alone.
func (g GivenUp) String() string {
	if g.Platform == "" {
		return g.Protection
	}

	return g.Protection + " on " + g.Platform
}

// GivenUp is every protection the entry gives up: those given up for every
// platform, then those of each platform, in order.
func (t Tool) GivenUp() []GivenUp {
	given := make([]GivenUp, 0, len(t.OptOut))

	for _, protection := range slices.Sorted(maps.Keys(t.OptOut)) {
		given = append(given, GivenUp{Protection: protection, Reason: t.OptOut[protection]})
	}

	targets := slices.SortedFunc(maps.Keys(t.Platform), func(one, other platform.Platform) int {
		return strings.Compare(one.String(), other.String())
	})

	for _, target := range targets {
		differs := t.Platform[target]

		for _, protection := range slices.Sorted(maps.Keys(differs.OptOut)) {
			given = append(given, GivenUp{
				Protection: protection, Platform: target.String(), Reason: differs.OptOut[protection],
			})
		}
	}

	return given
}

// Emulates reports whether the entry says that a platform runs programs built
// for another architecture of its system.
func (t Tool) Emulates(target platform.Platform) bool {
	_, givenUp := t.Platform[target].OptOut[OptOutEmulation]

	return givenUp
}
