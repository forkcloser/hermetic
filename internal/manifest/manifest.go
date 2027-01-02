// Package manifest reads a project's manifest, the file in which people write what
// the project decides: which tools, at which versions, from where, with which
// protections given up, and what its commands see.
//
// Reading is strict: a key this package does not know is an error, and so is a
// value it cannot hold. This build reads a part of the format the requirements
// describe; the rest is refused as unknown, never ignored.
//
//	schema = 1
//	platforms = ["darwin/arm64", "linux/amd64"]
//	path = ["{project}/.build/bin"]
//	env = { TMPDIR = "{project}/.build/tmp" }
//	pass-env = ["GITHUB_TOKEN"]
//	requires = { hermetic = ">= 1.2.0" }
//	cooldown = { default = "3d", "github:acme/*" = "0" }
//
//	[system.darwin]
//	git = "/usr/bin/git"
//	gcc = { file = "/usr/bin/gcc", optional = true }
//
//	[tools.fmt]
//	source = "https://example.org/fmt/{tag}/fmt_{version}_{os}_{arch}.{ext}"
//	version = "1.4.2"
//	tag = "v{version}"
//	ext = { default = "tar.gz", windows = "zip" }
//	provides = { fmt = "fmt_{os}_{arch}/bin/fmt{exe}" }
//	names.os = { darwin = "macOS" }
//	opt-out.authenticity = "not signed, no provenance"
//
//	[tools.fmt.platform."darwin/arm64"]
//	source = "https://example.org/fmt/{tag}/fmt_{version}_macOS_universal.zip"
//	unpack = "zip"
//
//	[artifacts.corpus]
//	source = "https://example.org/corpus-{version}.tar.zst"
//	version = "2026.10"
//	extract = true
//	opt-out.authenticity = "not signed"
package manifest

import (
	"errors"
	"fmt"
	"maps"
	"net/netip"
	"net/url"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	toml "go.farcloser.world/toml"

	"github.com/forkcloser/hermetic/internal/digest"
	"github.com/forkcloser/hermetic/internal/drawn"
	"github.com/forkcloser/hermetic/internal/locate"
	"github.com/forkcloser/hermetic/internal/platform"
)

const (
	// Directory is the directory of a project that holds its manifest.
	Directory = locate.Directory
	// File is the manifest's name in [Directory].
	File = locate.File
	// Schema is the format this package reads.
	Schema = 1
)

// Protections a manifest can give up, each with a reason.
const (
	// OptOutAuthenticity gives up, for one package, evidence that the publisher
	// released the bytes.
	OptOutAuthenticity = "authenticity"
	// OptOutTLSClassical settles, with one host, for TLS 1.3 with a key
	// exchange on the curve P-384 or P-521 alone: it gives up the post-quantum
	// hybrid exchange.
	OptOutTLSClassical = "tls-classical"
	// OptOutTLSLegacy settles, with one host, for TLS as Go defaults it: it
	// gives up TLS 1.3 and the long curves as well.
	OptOutTLSLegacy = "tls-legacy"
	// OptOutEmulation gives up, for one platform of one tool, that a program
	// is built for the platform's architecture: one built for another
	// architecture of the same system is taken, to run under emulation.
	OptOutEmulation = "emulation"
)

// Protections is every protection a package's entry can give up.
func Protections() []string {
	return []string{OptOutAuthenticity}
}

// HostProtections is every protection a manifest can give up with a host.
func HostProtections() []string {
	return []string{OptOutTLSClassical, OptOutTLSLegacy}
}

// PlatformProtections is the protections a tool gives up for one platform, in
// the platform's table.
func PlatformProtections() []string {
	return []string{OptOutEmulation}
}

// Host is what a project settles for with one host.
type Host struct {
	// GivesUp is the protection given up, one of [HostProtections].
	GivesUp string
	// Why is the reason the manifest gives.
	Why string
}

var (
	// ErrInvalid is the error for a manifest that cannot be used as it is
	// written.
	ErrInvalid = errors.New("invalid manifest")
	// ErrNewer is the error for a manifest written in a format later than
	// [Schema].
	ErrNewer = errors.New("manifest written for a newer hermetic")
)

// Manifest is a project's manifest, valid as a whole.
type Manifest struct {
	// Platforms is what the project is used on, in the manifest's order.
	Platforms []platform.Platform
	// Env is the variables the project sets, their values as written.
	Env map[string]string
	// PassEnv names the caller's variables the project asks for.
	PassEnv []string
	// Path is the directories the project adds to PATH, as written.
	Path []string
	// Locations is the directories the project names for its tools to write
	// to, by name, as written: each under {project}, {state} or {shared}.
	// [Manifest.Places] says where each is.
	Locations map[string]string
	// System is the programs of the host the project runs by name: by
	// operating system, as Go names it, then by name, the file each is. Nothing
	// else of the host is on the sealed PATH.
	System map[string]map[string]string
	// Optional is the programs of System, by operating system then by name,
	// that a host may lack: the environment stands without the program there,
	// where any other the host lacks refuses it.
	Optional map[string]map[string]bool
	// Hosts is the hosts the project settles for less than the hybrid key
	// exchange with, by host as a URL writes it. Every connection to one, for
	// whatever package, is held to what it says, and to nothing less.
	Hosts map[string]Host
	// Requires is the hermetic the project relies on, as written (">= 1.2.3"),
	// or empty.
	Requires string
	// Cooldown is how long a version has been published before the project
	// takes it, by origin; see [Manifest.CooldownOf].
	Cooldown map[string]time.Duration
	// Tools is the project's tools, by name.
	Tools map[string]Tool
	// Artifacts is the files the project uses and hermetic never runs, by
	// name: each a [Tool] that provides nothing and is the same on every
	// platform. No artifact has a tool's name.
	Artifacts map[string]Tool
	// Includes is the manifests of the same project this one takes packages
	// from, in the manifest's order; see [Manifest.Merge].
	Includes []Include
	// From is, for a package taken from an include, the include's path; a
	// package of the manifest's own is not in it.
	From map[string]string
}

// Tool is one tool's entry.
type Tool struct {
	// Source is where the tool's file is, with placeholders.
	Source string
	// Version is the version the project uses.
	Version string
	// Tag is the publisher's name for the release of a version, with
	// {version}: "v{version}". Empty, it is the version.
	Tag string
	// Unpack is how the file becomes a tree, on every platform; empty, it is
	// the platform's extension.
	Unpack string
	// Ext is the file's extension by operating system, and under "default" for
	// the others.
	Ext map[string]string
	// Platform is what differs for one platform, by platform.
	Platform map[platform.Platform]Override
	// Excluded is the platforms the tool is not for, each with the reason: on
	// one of them the tool is not there, and nothing answers to its names.
	// [Tool.For] reads it.
	Excluded map[platform.Platform]string
	// Provides maps each name the tool is run by to its path in the tree, with
	// placeholders.
	Provides map[string]string
	// OutsideLinks is the symbolic links of the tool's archives, by their path,
	// that are kept though they point out of the tree: any other is refused.
	OutsideLinks []string
	// OS and Arch map hermetic's names to the publisher's, where they differ.
	OS, Arch map[string]string
	// OptOut is the protections given up, each with its reason.
	OptOut map[string]string
	// Authenticity is the evidence the publisher offers, and whom from.
	Authenticity Authenticity
	// Versions is where the tool's versions are listed, when that is not where
	// its file is.
	Versions Versions
	// Overrides is the path of an include this entry takes the place of: its
	// package of the same name is not taken, and a name both provide is this
	// entry's. Empty, a name two packages share is an error.
	Overrides string
	// Unsealed is why the tool's names, when typed, run in the caller's own
	// environment with the manifest's variables on top, and empty for a tool
	// that runs sealed. It changes nothing under exec, where the caller's
	// environment is the sealed one.
	Unsealed string
}

// Versions is where a tool's versions are listed.
type Versions struct {
	// GitHubTags is owner/repository on GitHub, whose tags are the versions, as
	// the entry's tag writes them; empty, versions are the releases of the
	// source.
	GitHubTags string
}

// file and tool are the manifest as TOML holds it.
type file struct {
	Schema    int                          `toml:"schema"`
	Platforms []string                     `toml:"platforms"`
	Env       map[string]string            `toml:"env"`
	PassEnv   []string                     `toml:"pass-env"`
	Path      []string                     `toml:"path"`
	Locations map[string]string            `toml:"locations"`
	System    map[string]map[string]any    `toml:"system"`
	OptOut    map[string]map[string]string `toml:"opt-out"`
	Requires  requires                     `toml:"requires"`
	Cooldown  map[string]string            `toml:"cooldown"`
	Tools     map[string]tool              `toml:"tools"`
	Artifacts map[string]artifact          `toml:"artifacts"`
	Include   []include                    `toml:"include"`
}

type requires struct {
	Hermetic string `toml:"hermetic"`
}

type tool struct {
	Source       string              `toml:"source"`
	Version      string              `toml:"version"`
	Tag          string              `toml:"tag"`
	Unpack       string              `toml:"unpack"`
	Ext          map[string]string   `toml:"ext"`
	Provides     map[string]any      `toml:"provides"`
	OutsideLinks []string            `toml:"outside-links"`
	Platform     map[string]override `toml:"platform"`
	Exclude      map[string]string   `toml:"exclude"`
	Overrides    string              `toml:"overrides"`
	Unsealed     *string             `toml:"unsealed"`
	Names        names               `toml:"names"`
	OptOut       map[string]string   `toml:"opt-out"`
	Authenticity authenticity        `toml:"authenticity"`
	Versions     versions            `toml:"versions"`
}

type versions struct {
	GitHubTags string `toml:"github-tags"`
}

type names struct {
	OS   map[string]string `toml:"os"`
	Arch map[string]string `toml:"arch"`
}

var (
	toolName     = regexp.MustCompile(`^[a-z0-9][a-z0-9._+-]*$`)
	providedName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._+-]*$`)
	variableName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
	// A version is spliced into URLs and paths.
	version = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9.+_-]*$`)
	// A publisher's name for an operating system or an architecture, likewise.
	publisherName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)
	placeholder   = regexp.MustCompile(`\{[^{}]*\}`)
)

// Parse reads a manifest. What it returns is valid: every name, value and
// reference in it can be used without checking it again.
func Parse(content []byte) (Manifest, error) {
	read, err := decode(content)
	if err != nil {
		return Manifest{}, err
	}

	platforms, err := parsePlatforms(read.Platforms)
	if err != nil {
		return Manifest{}, err
	}

	cooldown, err := checkCooldown(read.Cooldown)
	if err != nil {
		return Manifest{}, err
	}

	hosts, err := checkHosts(read.OptOut)
	if err != nil {
		return Manifest{}, err
	}

	system, optional, systemErr := checkSystem(read.System)

	err = errors.Join(
		checkEnvironment(read.Env, read.PassEnv), checkPath(read.Path), checkLocations(read.Locations), systemErr,
	)
	if err != nil {
		return Manifest{}, err
	}

	if _, valid := parseRequirement(read.Requires.Hermetic); read.Requires.Hermetic != "" && !valid {
		return Manifest{}, fmt.Errorf("%w: requires.hermetic = %q is not \">= <major>.<minor>.<patch>\"",
			ErrInvalid, read.Requires.Hermetic)
	}

	parsed := Manifest{
		Platforms: platforms,
		Env:       read.Env,
		PassEnv:   read.PassEnv,
		Path:      read.Path,
		Locations: read.Locations,
		System:    system,
		Optional:  optional,
		Hosts:     hosts,
		Requires:  read.Requires.Hermetic,
		Cooldown:  cooldown,
		Tools:     map[string]Tool{},
		Artifacts: map[string]Tool{},
	}

	for name, entry := range read.Tools {
		checked, err := checkTool(name, entry)
		if err != nil {
			return Manifest{}, err
		}

		if len(checked.For(platforms)) == 0 {
			return Manifest{}, fmt.Errorf("%w: tools.%s.exclude leaves none of the project's platforms",
				ErrInvalid, name)
		}

		parsed.Tools[name] = checked
	}

	if err := parsed.artifacts(read.Artifacts); err != nil {
		return Manifest{}, err
	}

	includes, refused := checkIncludes(read.Include)
	parsed.Includes = includes

	if err := errors.Join(refused, parsed.checkOverrides(), parsed.checkReferences()); err != nil {
		return Manifest{}, err
	}

	return parsed, nil
}

// decode reads a manifest's document, of the one schema this hermetic reads and
// in text that is all drawn; what the document says is not checked yet.
func decode(content []byte) (file, error) {
	var read file

	// The reader names a key as the document writes it, whatever it holds.
	if err := toml.Decode(content, &read); err != nil {
		return file{}, fmt.Errorf("%w: %w", ErrInvalid, drawn.Error(err))
	}

	switch {
	case read.Schema > Schema:
		return file{}, fmt.Errorf(
			"%w: its schema is %d, and this hermetic reads up to %d",
			ErrNewer,
			read.Schema,
			Schema,
		)
	case read.Schema != Schema:
		return file{}, fmt.Errorf("%w: schema = %d is required, and it says %d", ErrInvalid, Schema, read.Schema)
	}

	return read, checkText(content)
}

// The tables of a manifest that hold its packages.
const (
	tableTools     = "tools"
	tableArtifacts = "artifacts"
)

// GivenUp is the protection given up with each host of [Manifest.Hosts].
func (m Manifest) GivenUp() map[string]string {
	givenUp := make(map[string]string, len(m.Hosts))

	for host, settled := range m.Hosts {
		givenUp[host] = settled.GivesUp
	}

	return givenUp
}

// Package is the entry of a tool or of an artifact, by its name: the two share
// their names, and what moves a version or reads an entry does not tell them
// apart. Artifact says which it is.
func (m Manifest) Package(name string) (entry Tool, artifact, found bool) {
	if entry, found = m.Tools[name]; found {
		return entry, false, true
	}

	entry, found = m.Artifacts[name]

	return entry, found, found
}

// Packages is the names of the manifest's tools, then of its artifacts, each in
// order.
func (m Manifest) Packages() []string {
	return slices.Concat(slices.Sorted(maps.Keys(m.Tools)), slices.Sorted(maps.Keys(m.Artifacts)))
}

// artifacts checks the artifacts of a manifest whose tools are read, and keeps
// them.
func (m Manifest) artifacts(read map[string]artifact) error {
	for name, entry := range read {
		if _, taken := m.Tools[name]; taken {
			return fmt.Errorf("%w: %s names a tool and an artifact", ErrInvalid, name)
		}

		checked, err := checkArtifact(name, entry)
		if err != nil {
			return err
		}

		m.Artifacts[name] = checked
	}

	return nil
}

// For is the platforms of a project the tool is there for, in the project's
// order: all of them but those the entry excludes.
func (t Tool) For(project []platform.Platform) []platform.Platform {
	if len(t.Excluded) == 0 {
		return project
	}

	return slices.DeleteFunc(slices.Clone(project), func(target platform.Platform) bool {
		_, excluded := t.Excluded[target]

		return excluded
	})
}

// checkExcluded checks the platforms an entry excludes: each is a platform,
// says why, and has nothing written for it.
func checkExcluded(table string, written map[string]string, overrides map[platform.Platform]Override,
) (map[platform.Platform]string, error) {
	excluded := make(map[platform.Platform]string, len(written))

	for name, why := range written {
		target, err := platform.Parse(name)

		switch {
		case err != nil:
			return nil, fmt.Errorf("%w: %s.exclude: %w", ErrInvalid, table, err)
		case strings.TrimSpace(why) == "":
			return nil, fmt.Errorf("%w: %s.exclude.%q says why", ErrInvalid, table, name)
		}

		if _, differs := overrides[target]; differs {
			return nil, fmt.Errorf("%w: %s excludes %s, and describes it under platform", ErrInvalid, table, target)
		}

		excluded[target] = why
	}

	return excluded, nil
}

func parsePlatforms(names []string) ([]platform.Platform, error) {
	if len(names) == 0 {
		return nil, fmt.Errorf("%w: platforms lists none", ErrInvalid)
	}

	platforms := make([]platform.Platform, 0, len(names))

	for _, name := range names {
		parsed, err := platform.Parse(name)
		if err != nil {
			return nil, fmt.Errorf("%w: platforms: %w", ErrInvalid, err)
		}

		if slices.Contains(platforms, parsed) {
			return nil, fmt.Errorf("%w: platforms lists %s twice", ErrInvalid, parsed)
		}

		platforms = append(platforms, parsed)
	}

	return platforms, nil
}

// checkEnvironment checks the names of the variables the project sets and asks
// for: PATH and hermetic's own are hermetic's to set.
func checkEnvironment(set map[string]string, pass []string) error {
	for name := range set {
		if err := checkVariable(name, false); err != nil {
			return err
		}
	}

	for _, name := range pass {
		if err := checkVariable(name, true); err != nil {
			return err
		}
	}

	for index, name := range pass {
		if slices.Contains(pass[:index], name) {
			return fmt.Errorf("%w: pass-env names %s twice", ErrInvalid, name)
		}
	}

	return nil
}

// forgeCredential is the one variable of hermetic's a project may ask its
// caller for: the token the hermetic it runs presents to GitHub, which does
// not pass otherwise.
const forgeCredential = "HERMETIC_GITHUB_TOKEN" // #nosec G101 -- a variable's name, never its value.

// checkVariable checks the name of a variable the manifest sets, or asks its
// caller for when passed. PATH and hermetic's own are neither, in whatever
// case: Windows reads a name without it.
func checkVariable(name string, passed bool) error {
	upper := strings.ToUpper(name)

	switch {
	case !variableName.MatchString(name):
		return fmt.Errorf("%w: %q is not a variable's name", ErrInvalid, name)
	case passed && name == forgeCredential:
		return nil
	case upper == forgeCredential:
		return fmt.Errorf("%w: %s is passed, by that name, and never set: pass-env = [%q]",
			ErrInvalid, name, forgeCredential)
	case upper == "PATH" || strings.HasPrefix(upper, "HERMETIC_"):
		return fmt.Errorf("%w: %s is hermetic's to set", ErrInvalid, name)
	}

	return nil
}

// The operating systems a manifest names host programs for, as Go names them.
const (
	systemDarwin  = "darwin"
	systemLinux   = "linux"
	systemWindows = "windows"
)

// A program of a Windows host is on a drive, written with backslashes.
var windowsProgram = regexp.MustCompile(`^[A-Za-z]:(\\[^\\/:*?"<>|{}]+)+$`)

// checkSystem checks the programs of the host the project runs by name: each
// is one file, written whole, since a name looked up on the host would run
// whatever the host has first. A program is written as its file, or as a
// table of its file and whether a host may lack it.
func checkSystem(read map[string]map[string]any) (map[string]map[string]string, map[string]map[string]bool, error) {
	files, optional := map[string]map[string]string{}, map[string]map[string]bool{}

	for system, programs := range read {
		if system != systemDarwin && system != systemLinux && system != systemWindows {
			return nil, nil, fmt.Errorf("%w: system.%s: the operating systems are %s, %s and %s",
				ErrInvalid, system, systemDarwin, systemLinux, systemWindows)
		}

		files[system], optional[system] = map[string]string{}, map[string]bool{}

		if err := oneCase("system."+system, slices.Collect(maps.Keys(programs))); err != nil {
			return nil, nil, err
		}

		for name, written := range programs {
			file, lacked, err := checkProgram(system, name, written)
			if err != nil {
				return nil, nil, err
			}

			files[system][name] = file

			if lacked {
				optional[system][name] = true
			}
		}
	}

	return files, optional, nil
}

// The keys of a program of the host written as a table.
const (
	programFile     = "file"
	programOptional = "optional"
)

// checkProgram checks one program of the host, and returns its file and
// whether a host may lack it.
func checkProgram(system, name string, written any) (string, bool, error) {
	where := "system." + system + "." + name

	file, optional := "", false

	switch said := written.(type) {
	case string:
		file = said
	case map[string]any:
		for key, value := range said {
			whole, isPath := value.(string)
			lacked, isFlag := value.(bool)

			switch {
			case key == programFile && isPath:
				file = whole
			case key == programOptional && isFlag:
				optional = lacked
			default:
				return "", false, fmt.Errorf("%w: %s: %s is not %s, a file's whole path, or %s, true or false",
					ErrInvalid, where, key, programFile, programOptional)
			}
		}
	default:
		return "", false, fmt.Errorf("%w: %s is a file's whole path, or a table of %s and %s",
			ErrInvalid, where, programFile, programOptional)
	}

	switch {
	case !providedName.MatchString(name):
		return "", false, fmt.Errorf("%w: %s: %q is not a name a program is run by", ErrInvalid, where, name)
	case strings.EqualFold(name, SelfName):
		return "", false, fmt.Errorf("%w: %s: the name is hermetic's own", ErrInvalid, where)
	case system == systemWindows && !windowsProgram.MatchString(file):
		return "", false, fmt.Errorf("%w: %s = %q is not a file's whole path, from its drive, with backslashes",
			ErrInvalid, where, file)
	case system != systemWindows && (!path.IsAbs(file) || path.Clean(file) != file || file == "/" ||
		strings.ContainsAny(file, "{}")):
		return "", false, fmt.Errorf("%w: %s = %q is not a file's whole path, from /", ErrInvalid, where, file)
	}

	return file, optional, nil
}

// checkPath checks the directories the project adds to PATH: each is under the
// project, since a directory anywhere else would bring in what nothing pins, and
// none can be read as two.
func checkPath(added []string) error {
	for index, entry := range added {
		under, inProject := strings.CutPrefix(entry, projectPlaceholder+"/")

		switch {
		case !inProject:
			return fmt.Errorf("%w: path: %q is not under %s/", ErrInvalid, entry, projectPlaceholder)
		case strings.ContainsAny(under, `{}\:;`) || path.Clean(under) != under ||
			under == ".." || strings.HasPrefix(under, "../"):
			return fmt.Errorf("%w: path: %q is not a directory of the project", ErrInvalid, entry)
		case slices.Contains(added[:index], entry):
			return fmt.Errorf("%w: path names %s twice", ErrInvalid, entry)
		}
	}

	return nil
}

func checkTool(name string, entry tool) (Tool, error) {
	table := "tools." + name

	invalid := func(format string, args ...any) error {
		return fmt.Errorf("%w: %s: %s", ErrInvalid, table, fmt.Sprintf(format, args...))
	}

	misplaced := checkAddress(table+".source", entry.Source)

	switch {
	case !toolName.MatchString(name):
		return Tool{}, fmt.Errorf("%w: %q is not a tool's name", ErrInvalid, name)
	case misplaced != nil:
		return Tool{}, misplaced
	case !version.MatchString(entry.Version):
		return Tool{}, invalid("version = %q is not a version", entry.Version)
	case entry.Unpack == "" && entry.Ext[extDefault] == "":
		return Tool{}, invalid("unpack is required, or ext with a default")
	case len(entry.Provides) == 0:
		return Tool{}, invalid("provides names nothing to run")
	case entry.Versions.GitHubTags != "" && !repositoryName.MatchString(entry.Versions.GitHubTags):
		return Tool{}, invalid("versions.github-tags = %q is not owner/repository", entry.Versions.GitHubTags)
	case entry.Unsealed != nil && strings.TrimSpace(*entry.Unsealed) == "":
		return Tool{}, invalid("unsealed says why the tool runs in the caller's environment, and says nothing")
	}

	overrides, err := checkDescription(table, entry)
	if err != nil {
		return Tool{}, err
	}

	excluded, err := checkExcluded(table, entry.Exclude, overrides)
	if err != nil {
		return Tool{}, err
	}

	provides, err := checkProvides(table, entry.Provides)
	if err != nil {
		return Tool{}, err
	}

	err = errors.Join(
		checkPlaceholders(table+".source", entry.Source, assetPlaceholders()...),
		checkPattern(table+".source", entry.Source),
		checkOutsideLinks(table, entry.OutsideLinks),
		checkNames(table+".names.os", "os", entry.Names.OS),
		checkNames(table+".names.arch", "arch", entry.Names.Arch),
		checkOptOuts(table, entry.OptOut),
	)
	if err != nil {
		return Tool{}, err
	}

	evidence, err := checkAuthenticity(table, entry.Authenticity)
	if err != nil {
		return Tool{}, err
	}

	checked := Tool{
		Source: entry.Source, Version: entry.Version, Tag: entry.Tag, Unpack: entry.Unpack, Ext: entry.Ext,
		Provides: provides, OutsideLinks: entry.OutsideLinks, Platform: overrides, Excluded: excluded,
		OS: entry.Names.OS, Arch: entry.Names.Arch, OptOut: entry.OptOut, Authenticity: evidence,
		Versions: Versions(entry.Versions), Overrides: entry.Overrides,
	}

	if entry.Unsealed != nil {
		checked.Unsealed = *entry.Unsealed
	}

	err = errors.Join(checked.checkExt(table), checkMajor(table, checked.Version, checked.written()...))
	if err != nil {
		return Tool{}, err
	}

	if _, givenUp := entry.OptOut[OptOutAuthenticity]; givenUp && len(checked.Evidence()) > 0 {
		return Tool{}, invalid("authenticity names evidence, and opt-out.%s gives it up: one or the other",
			OptOutAuthenticity)
	}

	return checked, nil
}

// checkProvides checks the names a tool is run by and where each is, and returns
// them by name. An entry writes a name with its path, or a path with the list of
// the names it answers to: the value tells which, a string or a list.
func checkProvides(table string, written map[string]any) (map[string]string, error) {
	provides := make(map[string]string, len(written))

	for key, value := range written {
		names, target, err := providedBy(table, key, value)
		if err != nil {
			return nil, err
		}

		for _, name := range names {
			if _, twice := provides[name]; twice {
				return nil, fmt.Errorf("%w: %s.provides names %q twice", ErrInvalid, table, name)
			}

			provides[name] = target

			if err := checkProvided(table, name, target); err != nil {
				return nil, err
			}
		}
	}

	return provides, oneCase(table+".provides", slices.Collect(maps.Keys(provides)))
}

// SelfName is the name hermetic itself is run by wherever a project's names
// are: no package provides it and no program of the host is run by it.
const SelfName = "hermetic"

// oneCase refuses names of which two differ by case alone. They are one name
// on a system whose files are named without regard to case, and a manifest is
// every system's: it holds none that only some can tell apart.
func oneCase(where string, names []string) error {
	slices.Sort(names)

	spelled := make(map[string]string, len(names))

	for _, name := range names {
		folded := strings.ToLower(name)

		if other, twice := spelled[folded]; twice {
			return fmt.Errorf(
				"%w: %s: %s and %s differ by case alone, and are one name",
				ErrInvalid,
				where,
				other,
				name,
			)
		}

		spelled[folded] = name
	}

	return nil
}

// providedBy reads one key of provides and its value: the names, and the path
// they are at.
func providedBy(table, key string, value any) ([]string, string, error) {
	switch value := value.(type) {
	case string:
		return []string{key}, value, nil
	case []any:
		if len(value) == 0 {
			return nil, "", fmt.Errorf("%w: %s.provides: %q answers to no name", ErrInvalid, table, key)
		}

		names := make([]string, 0, len(value))

		for _, each := range value {
			name, isName := each.(string)
			if !isName {
				return nil, "", fmt.Errorf("%w: %s.provides: %q answers to %v, which is not a name",
					ErrInvalid, table, key, each)
			}

			names = append(names, name)
		}

		return names, key, nil
	default:
		return nil, "", fmt.Errorf("%w: %s.provides.%s is neither a path nor a list of names", ErrInvalid, table, key)
	}
}

// checkPattern checks where a source holds "*", any run of characters: in its
// file's name alone, which is found among the files of a release.
func checkPattern(where, source string) error {
	if directory, _ := path.Split(source); strings.Contains(directory, "*") {
		return fmt.Errorf("%w: %s = %q holds * elsewhere than in its file's name", ErrInvalid, where, source)
	}

	return nil
}

// checkOutsideLinks checks the links an entry accepts though they point out of
// the tree: each is the path of an entry of the archive, written once.
func checkOutsideLinks(table string, links []string) error {
	for index, link := range links {
		switch {
		case link == "" || strings.Contains(link, `\`) || path.Clean(link) != link ||
			!filepath.IsLocal(filepath.FromSlash(link)):
			return fmt.Errorf("%w: %s.outside-links: %q is not a path inside the package", ErrInvalid, table, link)
		case slices.Contains(links[:index], link):
			return fmt.Errorf("%w: %s.outside-links names %q twice", ErrInvalid, table, link)
		}
	}

	return nil
}

// checkProvided checks one name a tool is run by and where it is.
func checkProvided(table, name, target string) error {
	switch {
	case !providedName.MatchString(name):
		return fmt.Errorf("%w: %s.provides: %q is not a command's name", ErrInvalid, table, name)
	case strings.EqualFold(name, SelfName):
		return fmt.Errorf("%w: %s.provides.%s: the name is hermetic's own", ErrInvalid, table, name)
	case target == "" || strings.Contains(target, `\`) || path.IsAbs(target) || path.Clean(target) != target ||
		target == ".." || strings.HasPrefix(target, "../"):
		return fmt.Errorf("%w: %s.provides.%s = %q is not a path inside the package", ErrInvalid, table, name, target)
	}

	return checkPlaceholders(table+".provides."+name, target, assetPlaceholders()...)
}

// checkNames checks the publisher's names for operating systems (kind "os") or
// architectures (kind "arch").
func checkNames(table, kind string, renamed map[string]string) error {
	for ours, theirs := range renamed {
		switch {
		case !known(kind, ours):
			return fmt.Errorf("%w: %s: %q is not one of hermetic's names", ErrInvalid, table, ours)
		case !publisherName.MatchString(theirs):
			return fmt.Errorf("%w: %s.%s = %q cannot be part of a URL", ErrInvalid, table, ours, theirs)
		}
	}

	return nil
}

// checkOptOuts checks the protections a tool gives up.
func checkOptOuts(table string, optOuts map[string]string) error {
	for protection, reason := range optOuts {
		switch {
		case slices.Contains(HostProtections(), protection):
			return fmt.Errorf("%w: %s.opt-out.%s: what is given up with a host is said once, for the project: "+
				"[opt-out.%s], then \"<host>\" = \"<why>\"", ErrInvalid, table, protection, protection)
		case slices.Contains(PlatformProtections(), protection):
			return fmt.Errorf("%w: %s.opt-out.%s: what is given up for a platform is said for that platform: "+
				"[%s.platform.\"<platform>\"], then opt-out.%s = \"<why>\"",
				ErrInvalid, table, protection, table, protection)
		case !slices.Contains(Protections(), protection):
			return fmt.Errorf("%w: %s.opt-out.%s is not a protection (%s)",
				ErrInvalid, table, protection, strings.Join(Protections(), ", "))
		case strings.TrimSpace(reason) == "":
			return fmt.Errorf("%w: %s.opt-out.%s gives no reason", ErrInvalid, table, protection)
		}
	}

	return nil
}

// checkHosts reads the hosts a manifest settles for less with: a table for each
// protection, a reason for each host.
func checkHosts(read map[string]map[string]string) (map[string]Host, error) {
	var hosts map[string]Host

	for _, protection := range slices.Sorted(maps.Keys(read)) {
		if !slices.Contains(HostProtections(), protection) {
			return nil, fmt.Errorf("%w: opt-out.%s is not a protection given up with a host (%s)",
				ErrInvalid, protection, strings.Join(HostProtections(), ", "))
		}

		for host, why := range read[protection] {
			switch had, twice := hosts[host]; {
			case !carried(host):
				return nil, fmt.Errorf("%w: opt-out.%s: %+q is not %s", ErrInvalid, protection, host, hostForm)
			case strings.TrimSpace(why) == "":
				return nil, fmt.Errorf("%w: opt-out.%s.%q gives no reason", ErrInvalid, protection, host)
			case twice:
				return nil, fmt.Errorf("%w: opt-out: %s is under %s and %s: a host is held to one level",
					ErrInvalid, host, had.GivesUp, protection)
			}

			if hosts == nil {
				hosts = map[string]Host{}
			}

			hosts[host] = Host{GivesUp: protection, Why: why}
		}
	}

	return hosts, nil
}

// hostForm is what [carried] holds a host to, for the one who wrote another.
const hostForm = "a host as a URL carries it: a name of lower-case letters, digits, hyphens and dots, or an " +
	"address, with its port or none and nothing before it (a name in other letters is written in its xn-- form)"

// carried reports whether a host is written as a URL carries it to a server: a
// name in lower case and in ASCII, or an address, with its port or none. A name
// in other letters has an ASCII form, which is the one asked for. Written in
// its letters it can draw as another host does, to the one who approves what
// the manifest says. A host is one host: a pattern is none.
func carried(host string) bool {
	parsed, err := url.Parse("https://" + host)
	if err != nil {
		return false
	}

	name := parsed.Hostname()
	written := name

	if strings.HasPrefix(host, "[") {
		// A zone names an interface of this machine, and no host.
		literal, notOne := netip.ParseAddr(name)
		if notOne != nil || literal.Zone() != "" || name != strings.ToLower(name) {
			return false
		}

		written = "[" + name + "]"
	} else if name == "" || strings.ContainsFunc(name, func(letter rune) bool {
		return (letter < 'a' || letter > 'z') && (letter < '0' || letter > '9') && letter != '-' && letter != '.'
	}) {
		return false
	}

	// Whatever else the parser took from it is not the host's.
	return host == written || (parsed.Port() != "" && host == written+":"+parsed.Port())
}

// checkAddress checks where a file is: an https URL whose host is written as
// [carried] reads one, and a path after it. Nothing is before the host: what
// is written before an @ draws as the host and is not it. And the host ends
// where the path starts: with none, what an address made of this one adds
// ({url}.sig) would be read as more of the host.
func checkAddress(where, address string) error {
	after, secure := strings.CutPrefix(address, "https://")
	if !secure {
		return fmt.Errorf("%w: %s = %q is not an https URL", ErrInvalid, where, address)
	}

	host, _, pathed := strings.Cut(after, "/")
	if !carried(host) {
		return fmt.Errorf("%w: %s = %+q: %+q is not %s", ErrInvalid, where, address, host, hostForm)
	}

	if !pathed {
		return fmt.Errorf("%w: %s = %+q names a host and no file: nothing follows %+q, not a /",
			ErrInvalid, where, address, host)
	}

	return nil
}

// Decision is the digest of what the tool's entry decides about which bytes the
// project uses. A lock made for another decision is stale. The reason of an
// opt-out is not part of it: rewording one changes nothing that was resolved.
//
// It is the digest of one line per field, sorted, each a name, a tab, the value
// quoted as a Go string, and a newline.
func (t Tool) Decision() digest.Digest {
	lines := []string{
		line("source", t.Source),
		line("version", t.Version),
		line("unpack", t.Unpack),
	}

	for name, where := range t.Provides {
		lines = append(lines, line("provides."+name, where))
	}

	for _, link := range t.OutsideLinks {
		lines = append(lines, line("outside-links", link))
	}

	for ours, theirs := range t.OS {
		lines = append(lines, line("names.os."+ours, theirs))
	}

	for ours, theirs := range t.Arch {
		lines = append(lines, line("names.arch."+ours, theirs))
	}

	for protection := range t.OptOut {
		lines = append(lines, line("opt-out."+protection, ""))
	}

	// The reason is not part of it, as an opt-out's is not.
	for target := range t.Excluded {
		lines = append(lines, line("exclude."+target.String(), ""))
	}

	lines = append(lines, t.Authenticity.decisions()...)
	lines = append(lines, t.described()...)

	slices.Sort(lines)

	return digest.Of([]byte(strings.Join(lines, "")))
}

// known reports whether name is hermetic's name for an operating system
// (kind "os") or an architecture (kind "arch").
func known(kind, name string) bool {
	return slices.ContainsFunc(platform.All(), func(each platform.Platform) bool {
		return (kind == "os" && each.OS() == name) || (kind == "arch" && each.Arch() == name)
	})
}

func line(name, value string) string {
	return name + "\t" + strconv.Quote(value) + "\n"
}
