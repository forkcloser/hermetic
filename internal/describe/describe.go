// Package describe writes the description of a tool from the names of the files
// its publisher released: which file is for which platform, how each is named,
// and how each becomes a tree.
//
// It reads names and nothing else. What it recognises is the usual naming: an
// operating system, an architecture and an extension somewhere in the name. A
// release named otherwise is described by hand.
package describe

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/forkcloser/hermetic/internal/platform"
)

// ErrUnrecognised is the error for a release whose files do not say which
// platform each is for.
var ErrUnrecognised = errors.New("the release's files are not recognised")

// Formats hermetic unpacks, as a manifest names them.
const (
	formatNone  = "none"
	formatZip   = "zip"
	formatTarGz = "tar.gz"
	darwinOS    = "darwin"
	linuxOS     = "linux"
	windowsOS   = "windows"
	amd64       = "amd64"
	arm64       = "arm64"
	exe         = ".exe"
)

// Placeholders of a manifest's description.
const (
	versionPlaceholder = "{version}"
	tagPlaceholder     = "{tag}"
	osPlaceholder      = "{os}"
	archPlaceholder    = "{arch}"
	extPlaceholder     = "{ext}"
	exePlaceholder     = "{exe}"
)

// spelling is one way publishers write an operating system or an architecture.
// The earlier of two that match the same name is the one meant, so the longer
// come first.
type spelling struct {
	ours, theirs string
}

func systems() []spelling {
	return []spelling{
		{darwinOS, "apple-darwin"},
		{darwinOS, "darwin"},
		{darwinOS, "macos"},
		{darwinOS, "osx"},
		{darwinOS, "mac"},
		{linuxOS, "unknown-linux-musl"},
		{linuxOS, "unknown-linux-gnu"},
		{linuxOS, "linux-musl"},
		{linuxOS, "linux-gnu"},
		{linuxOS, "linux"},
		{windowsOS, "pc-windows-msvc"},
		{windowsOS, "pc-windows-gnu"},
		{windowsOS, "windows"},
		{windowsOS, "win64"},
		{windowsOS, "win"},
	}
}

func architectures() []spelling {
	return []spelling{
		{amd64, "x86_64"},
		{amd64, "amd64"},
		{amd64, "x64"},
		{arm64, "aarch64"},
		{arm64, "arm64"},
	}
}

// extensions maps what a file's name ends with to how the file is unpacked, the
// preferred first.
func extensions() []spelling {
	return []spelling{
		{formatTarGz, "tar.gz"},
		{formatTarGz, "tgz"},
		{"tar.xz", "tar.xz"},
		{"tar.zst", "tar.zst"},
		{"tar.bz2", "tar.bz2"},
		{formatZip, formatZip},
	}
}

// file is one file of a release, read as a tool's file for a platform.
type file struct {
	name string
	// template is the name with what varies replaced by placeholders, and
	// plain the name with the version and the tag alone replaced.
	template, plain string
	// system and architecture are the publisher's spellings, as written.
	system, architecture string
	os, arch             string
	// ext is the extension as written, without its dot, and unpack what it
	// means; a file with none is the executable itself.
	ext, unpack string
	// libc is "musl", "gnu" or empty.
	libc string
}

// Description is how a release's files are named, for a set of platforms.
type Description struct {
	// Source is the name of the tool's file, with placeholders.
	Source string
	// Unpack is how the file becomes a tree, when Source writes no {ext}.
	Unpack string
	// Ext is the extension by operating system, and under "default" for the
	// others, when Source writes {ext}.
	Ext map[string]string
	// OS and Arch are the publisher's names where they differ from hermetic's.
	OS, Arch map[string]string
	// Differs is, for a platform whose file is named another way, its name
	// with {version} and {tag} alone, and how it is unpacked.
	Differs map[platform.Platform]Differing
	// Files is the file recognised for each platform, as released.
	Files map[platform.Platform]string
}

// Differing is the file of a platform that the description's Source does not
// name.
type Differing struct {
	Source, Unpack string
}

// Recognise describes the files of a release, named names, of a version
// released under a tag, for platforms. A platform with no file is
// [ErrUnrecognised], and the error lists the files.
func Recognise(version, tag string, names []string, platforms []platform.Platform) (Description, error) {
	chosen := make(map[platform.Platform]file, len(platforms))

	for _, target := range platforms {
		found, ok := choose(version, tag, names, target)
		if !ok {
			return Description{}, fmt.Errorf("%w: none is for %s among %s",
				ErrUnrecognised, target, strings.Join(slices.Sorted(slices.Values(names)), ", "))
		}

		chosen[target] = found
	}

	return describe(chosen, platforms), nil
}

// Template replaces, in a path or a name of a release, the version and the tag
// by their placeholders.
func Template(text, version, tag string) string {
	if tag != version {
		text = strings.ReplaceAll(text, tag, tagPlaceholder)
	}

	return strings.ReplaceAll(text, version, versionPlaceholder)
}

// describe finds the one naming most platforms share, and writes the others as
// what differs.
func describe(chosen map[platform.Platform]file, platforms []platform.Platform) Description {
	described := Description{
		OS: map[string]string{}, Arch: map[string]string{},
		Differs: map[platform.Platform]Differing{}, Files: map[platform.Platform]string{},
	}

	for target, each := range chosen {
		described.Files[target] = each.name
	}

	var (
		shared  = mostShared(chosen, platforms)
		uniform = sameExtension(chosen, shared)
		exts    = map[string]string{}
		base    file
		based   bool
	)

	// A platform follows the shared naming when it has the shared template and
	// spells its system, its architecture and its extension as the platforms
	// before it did. An extension that is not a format's own name ("tgz")
	// cannot be one of several: {ext} is also how the file is unpacked.
	for _, target := range platforms {
		each := chosen[target]

		agrees := each.template == shared &&
			consistent(described.OS, each.os, each.system) &&
			consistent(described.Arch, each.arch, each.architecture) &&
			consistent(exts, each.os, each.ext) && (uniform || each.ext == each.unpack)

		if !agrees {
			described.Differs[target] = Differing{Source: each.plain, Unpack: each.unpack}

			continue
		}

		described.OS[each.os], described.Arch[each.arch], exts[each.os] = each.system, each.architecture, each.ext

		// One always does: of the files with the shared template, the first
		// when they have one extension, and one whose extension is a format's
		// name when they have several.
		if !based {
			base, based = each, true
		}
	}

	unrenamed(described.OS)
	unrenamed(described.Arch)

	described.Source, described.Unpack, described.Ext = extension(shared, exts, base)

	return described
}

// sameExtension reports whether the files that have a template all have one
// extension.
func sameExtension(chosen map[platform.Platform]file, template string) bool {
	extensions := map[string]bool{}

	for _, each := range chosen {
		if each.template == template {
			extensions[each.ext] = true
		}
	}

	return len(extensions) == 1
}

// unrenamed drops the names a publisher spells as hermetic does.
func unrenamed(names map[string]string) {
	for ours, theirs := range names {
		if ours == theirs {
			delete(names, ours)
		}
	}
}

// extension finishes a shared template with its extension: written as it is
// when every system has the same, and as {ext} with one per system otherwise.
func extension(shared string, exts map[string]string, first file) (source, unpack string, ext map[string]string) {
	different := slices.Compact(slices.Sorted(maps.Values(exts)))

	switch {
	case first.ext == "":
		return shared, formatNone, nil
	case len(different) == 1:
		return strings.ReplaceAll(shared, extPlaceholder, first.ext), first.unpack, nil
	}

	// The extension most systems have is the default, the first in order on a
	// tie.
	count := map[string]int{}
	for _, each := range exts {
		count[each]++
	}

	usual := different[0]
	for _, each := range different {
		if count[each] > count[usual] {
			usual = each
		}
	}

	ext = map[string]string{"default": usual}

	for system, each := range exts {
		if each != usual {
			ext[system] = each
		}
	}

	return shared, "", ext
}

// consistent reports whether a spelling is the one already recorded for a
// name, or the first.
func consistent(recorded map[string]string, ours, theirs string) bool {
	known, found := recorded[ours]

	return !found || known == theirs
}

// mostShared is the template most platforms have, the first platform's on a tie.
func mostShared(chosen map[platform.Platform]file, platforms []platform.Platform) string {
	count := map[string]int{}
	for _, target := range platforms {
		count[chosen[target].template]++
	}

	shared := chosen[platforms[0]].template

	for _, target := range platforms {
		if each := chosen[target].template; count[each] > count[shared] {
			shared = each
		}
	}

	return shared
}

// choose finds the file of a release for one platform: the one for its system
// and architecture, statically linked before any other on Linux, an archive
// before a bare executable.
func choose(version, tag string, names []string, target platform.Platform) (file, bool) {
	musl := strings.HasSuffix(target.String(), "-musl")

	var (
		best  file
		found bool
		rank  = -1
	)

	for _, name := range slices.Sorted(slices.Values(names)) {
		read, ok := read(name, version, tag)
		if !ok || read.os != target.OS() || read.arch != target.Arch() || (musl && read.libc == "gnu") {
			continue
		}

		if each := read.rank(); !found || each < rank {
			best, rank, found = read, each, true
		}
	}

	return best, found
}

// rank orders the files that fit one platform: the lower, the better.
func (f file) rank() int {
	rank := 0

	switch f.libc {
	case "musl":
	case "":
		rank += 10
	default:
		rank += 20
	}

	for i, each := range extensions() {
		if each.theirs == f.ext {
			return rank + i
		}
	}

	return rank + len(extensions())
}

// read reads a file's name as a tool's file. It is none when the name does not
// say a system and an architecture, or ends as something that is not a tool:
// a signature, a list of checksums, a system package.
func read(name, version, tag string) (file, bool) {
	found := file{name: name, plain: Template(name, version, tag)}
	rest := name

	for _, each := range extensions() {
		if cut, ok := strings.CutSuffix(strings.ToLower(rest), "."+each.theirs); ok {
			found.ext, found.unpack = rest[len(cut)+1:], each.ours
			rest = rest[:len(cut)]

			break
		}
	}

	if found.ext == "" {
		found.unpack = formatNone
	}

	system, okSystem := locate(rest, systems())
	architecture, okArch := locate(rest, architectures())

	if !okSystem || !okArch || overlap(system, architecture) || unwanted(rest) {
		return file{}, false
	}

	found.os, found.system = system.ours, rest[system.start:system.end]
	found.arch, found.architecture = architecture.ours, rest[architecture.start:architecture.end]

	switch {
	case strings.Contains(strings.ToLower(rest), "musl"):
		found.libc = "musl"
	case strings.Contains(strings.ToLower(rest), "gnu"):
		found.libc = "gnu"
	}

	found.template = placed(rest, version, tag, system, architecture)

	switch {
	case found.ext != "":
		found.template += "." + extPlaceholder
	case found.os != windowsOS:
		// {exe} is empty off Windows: the one name then serves every system.
		found.template += exePlaceholder
	default:
		if cut, ok := strings.CutSuffix(found.template, exe); ok {
			found.template = cut + exePlaceholder
		}
	}

	return found, true
}

// unwanted reports whether a name that says a system and an architecture is
// still not a tool's file.
func unwanted(name string) bool {
	lower := strings.ToLower(name)

	for _, each := range []string{
		".sha256", ".sha512", ".sig", ".asc", ".pem", ".minisig", ".sigstore", ".bundle", ".json", ".jsonl",
		".txt", ".deb", ".rpm", ".apk", ".msi", ".pkg", ".dmg", ".appimage", ".sbom", ".spdx", ".cdx",
		".crt", ".cert", ".pub", ".md5", ".sha1", ".sha256sum", ".zsync", ".gz", ".xz", ".bz2", ".zst", ".7z",
		".snap", ".yml", ".yaml",
	} {
		if strings.HasSuffix(lower, each) {
			return true
		}
	}

	return false
}

// found is where a spelling is in a name.
type found struct {
	ours       string
	start, end int
}

func overlap(one, other found) bool {
	return one.start < other.end && other.start < one.end
}

// locate finds the first spelling written in a name as a word of its own:
// "win" is not in "darwin", nor "arm64" in "arm64e".
func locate(name string, spellings []spelling) (found, bool) {
	lower := strings.ToLower(name)

	for _, each := range spellings {
		for from := 0; ; {
			at := strings.Index(lower[from:], each.theirs)
			if at < 0 {
				break
			}

			start, end := from+at, from+at+len(each.theirs)
			if !alphanumeric(lower, start-1) && !alphanumeric(lower, end) {
				return found{ours: each.ours, start: start, end: end}, true
			}

			from = start + 1
		}
	}

	return found{}, false
}

func alphanumeric(text string, at int) bool {
	if at < 0 || at >= len(text) {
		return false
	}

	char := text[at]

	return char >= 'a' && char <= 'z' || char >= '0' && char <= '9'
}

// placed is a name with its system, its architecture, its version and its tag
// replaced by their placeholders.
func placed(name, version, tag string, system, architecture found) string {
	first, second := system, architecture
	firstHolder, secondHolder := osPlaceholder, archPlaceholder

	if architecture.start < system.start {
		first, second = architecture, system
		firstHolder, secondHolder = archPlaceholder, osPlaceholder
	}

	return Template(name[:first.start], version, tag) + firstHolder +
		Template(name[first.end:second.start], version, tag) + secondHolder +
		Template(name[second.end:], version, tag)
}

// Beside returns, for a file named as one platform's is, the names the file of
// another platform may have, the likeliest first: the same name with the other
// system and architecture, each as publishers spell it, and the extension the
// other system's file may end with. A name that says no platform has none.
//
// It is for a publisher that lists nothing: each name is a guess, to be held to
// what the publisher serves.
func Beside(name, version string, target platform.Platform) ([]string, bool) {
	given, ok := read(name, version, version)
	if !ok {
		return nil, false
	}

	if given.os == target.OS() && given.arch == target.Arch() {
		return []string{name}, true
	}

	names := []string{}

	for _, system := range spelled(systems(), target.OS(), given.os, given.system) {
		for _, architecture := range spelled(architectures(), target.Arch(), given.arch, given.architecture) {
			for _, ext := range endings(given.ext, target.OS()) {
				suffix := ""
				if target.OS() == windowsOS {
					suffix = exe
				}

				names = append(names, strings.NewReplacer(
					versionPlaceholder, version, tagPlaceholder, version,
					osPlaceholder, system, archPlaceholder, architecture,
					extPlaceholder, ext, exePlaceholder, suffix,
				).Replace(given.template))
			}
		}
	}

	return names, true
}

// spelled is the ways publishers write one of ours, the one this publisher
// wrote first when it is the same, and each as this publisher capitalises.
func spelled(spellings []spelling, ours, givenOurs, givenTheirs string) []string {
	var written []string

	if ours == givenOurs {
		written = append(written, givenTheirs)
	}

	capitalised := givenTheirs != strings.ToLower(givenTheirs)

	for _, each := range spellings {
		if each.ours != ours {
			continue
		}

		if capitalised {
			written = append(written, strings.ToUpper(each.theirs[:1])+each.theirs[1:])
		}

		written = append(written, each.theirs)
	}

	// Apple's own spelling, which a publisher who capitalises nothing else
	// still writes: "macOS" beside "linux".
	if ours == darwinOS {
		written = append(written, "macOS")
	}

	seen := map[string]bool{}

	return slices.DeleteFunc(written, func(each string) bool {
		again := seen[each]
		seen[each] = true

		return again
	})
}

// endings is the extensions the file of a system may end with, given the one
// another system's file does: the same, and a zip on Windows.
func endings(given, system string) []string {
	if given == "" || system != windowsOS || given == formatZip {
		return []string{given}
	}

	return []string{formatZip, given}
}

// Unpack is how a file with a name becomes a tree, by what the name ends with:
// kept as it is when that is no archive hermetic unpacks.
func Unpack(name string) string {
	for _, each := range extensions() {
		if strings.HasSuffix(strings.ToLower(name), "."+each.theirs) {
			return each.ours
		}
	}

	return formatNone
}
