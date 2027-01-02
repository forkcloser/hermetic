package manifest

import (
	"errors"
	"fmt"
	"maps"
	"path"
	"slices"
	"strings"

	"github.com/forkcloser/hermetic/internal/platform"
)

// Include is a manifest of the same project that this one takes packages from.
type Include struct {
	// Path is where it is, from the project's directory, with forward slashes.
	Path string
	// Exclude is the names of its packages that are not taken.
	Exclude []string
	// Frozen is whether the file is not the project's to change: it and its
	// lock move as one, with whatever keeps them, and no command of the project
	// rewrites either.
	Frozen bool
}

// Included is an include as read: the manifest at its path, with what that
// manifest includes itself already merged into it.
type Included struct {
	Path     string
	Manifest Manifest
}

type include struct {
	Path    string   `toml:"path"`
	Exclude []string `toml:"exclude"`
	Frozen  bool     `toml:"frozen"`
}

// extension is how a manifest's file is named; its lock is the same name with
// the lock's.
const extension = ".toml"

// LockBeside is where the lock of an included manifest is, from its path: beside
// it, under the same name.
func LockBeside(include string) string {
	return strings.TrimSuffix(include, extension) + ".lock"
}

// checkIncludes checks the includes of a manifest as written: each a path
// inside the project, once.
func checkIncludes(read []include) ([]Include, error) {
	checked, seen := make([]Include, 0, len(read)), make(map[string]struct{}, len(read))

	for _, each := range read {
		_, twice := seen[each.Path]
		invalid := func(format string, args ...any) error {
			return fmt.Errorf("%w: include %q: %s", ErrInvalid, each.Path, fmt.Sprintf(format, args...))
		}

		switch {
		// A path is the project's own: nothing above it, nothing absolute, and
		// written one way, so that the same file is the same include.
		case each.Path == "" || path.IsAbs(each.Path) || path.Clean(each.Path) != each.Path ||
			strings.HasPrefix(each.Path, "..") || strings.ContainsAny(each.Path, `\:`):
			return nil, invalid("path is a file of the project, from its directory, with forward slashes")
		case !strings.HasSuffix(each.Path, extension):
			return nil, invalid("path ends in %s: its lock is beside it, in .lock", extension)
		case each.Path == path.Join(Directory, File):
			return nil, invalid("it is the project's own manifest")
		case twice:
			return nil, invalid("it is included twice")
		}

		seen[each.Path] = struct{}{}

		for _, name := range each.Exclude {
			if !toolName.MatchString(name) {
				return nil, invalid("exclude: %q is not a package's name", name)
			}
		}

		checked = append(checked, Include(each))
	}

	return checked, nil
}

// checkOverrides refuses an entry that overrides an include the manifest has
// not.
func (m Manifest) checkOverrides() error {
	included := make(map[string]struct{}, len(m.Includes))
	for _, each := range m.Includes {
		included[each.Path] = struct{}{}
	}

	for name, entry := range m.Tools {
		if entry.Overrides == "" {
			continue
		}

		if _, is := included[entry.Overrides]; !is {
			return fmt.Errorf("%w: tools.%s: overrides = %q is not a path the manifest includes",
				ErrInvalid, name, entry.Overrides)
		}
	}

	return nil
}

// Merge is the manifest with the packages of what it includes: the effective
// manifest of a project. Read has each of [Manifest.Includes], in their order.
//
// Every package of an include is taken, under its name, but those the include
// excludes and the one an entry of this manifest overrides. A name two
// packages have is an error: nothing decides by order. The programs of the
// host an include runs by name and the environment it sets are the project's
// too: a program two manifests name is one when both name the same file, a
// variable two set is one when both give it the same value, and each is an
// error otherwise. What an include adds to PATH comes after what this manifest
// adds, in the order of the includes. The
// platforms are this manifest's, and an include that is not for one of them a
// package is taken for is refused.
func (m Manifest) Merge(read []Included) (Manifest, error) {
	merged := m
	merged.Tools, merged.Artifacts = maps.Clone(m.Tools), maps.Clone(m.Artifacts)
	merged.Env, merged.PassEnv, merged.Path = maps.Clone(m.Env), slices.Clone(m.PassEnv), slices.Clone(m.Path)
	merged.Locations = maps.Clone(m.Locations)
	merged.From, merged.Hosts = map[string]string{}, maps.Clone(m.Hosts)
	merged.System, merged.Optional = map[string]map[string]string{}, map[string]map[string]bool{}

	for system, programs := range m.System {
		merged.System[system] = maps.Clone(programs)
	}

	for system, programs := range m.Optional {
		merged.Optional[system] = maps.Clone(programs)
	}

	// What is passed and added already, across the includes.
	said := lists{passed: set(merged.PassEnv), added: set(merged.Path)}

	for index, each := range m.Includes {
		if index >= len(read) || read[index].Path != each.Path {
			return Manifest{}, fmt.Errorf("%w: include %q was not read", ErrInvalid, each.Path)
		}

		if err := take(&merged, m, each, read[index].Manifest); err != nil {
			return Manifest{}, err
		}

		if err := takeSystem(&merged, each, read[index].Manifest); err != nil {
			return Manifest{}, err
		}

		if err := takeEnvironment(&merged, said, each, read[index].Manifest); err != nil {
			return Manifest{}, err
		}
	}

	if err := merged.references(); err != nil {
		return Manifest{}, err
	}

	return merged, nil
}

// lists is what a manifest being merged passes and adds to PATH already, as
// sets: each list is long as its authors made it, and is not searched once
// for each entry an include brings.
type lists struct {
	passed, added map[string]struct{}
}

// stated refuses what a manifest says of an include that the include does not
// bear out: a statement gone stale says so.
func stated(own Manifest, from Include, read Manifest) error {
	invalid := func(format string, args ...any) error {
		return fmt.Errorf("%w: include %q: %s", ErrInvalid, from.Path, fmt.Sprintf(format, args...))
	}

	for _, name := range from.Exclude {
		if _, _, found := read.Package(name); !found {
			return invalid("exclude: it has no package named %s", name)
		}
	}

	// Made for the first entry that asks.
	var provided map[platform.Platform]map[string]struct{}

	for name, entry := range own.Tools {
		if _, _, found := read.Package(name); entry.Overrides != from.Path || found {
			continue
		}

		if provided == nil {
			provided = provides(read, own)
		}

		if !shares(entry, provided, own) {
			return invalid(
				"tools.%s overrides it, and it has no package named %s, and none that provides a name %s does",
				name,
				name,
				name,
			)
		}
	}

	return nil
}

// take adds the packages of one include to merged, a manifest being merged from
// own.
func take(merged *Manifest, own Manifest, from Include, read Manifest) error {
	if err := stated(own, from, read); err != nil {
		return err
	}

	excluded := set(from.Exclude)

	for _, name := range read.Packages() {
		if _, left := excluded[name]; left || own.Tools[name].Overrides == from.Path {
			continue
		}

		entry, artifact, _ := read.Package(name)

		// A tool that is for none of the project's platforms is not the
		// project's: its name is free here, and nothing of it is locked.
		if !artifact && len(entry.For(own.Platforms)) == 0 {
			continue
		}

		if err := merged.taken(own, from, read, name); err != nil {
			return fmt.Errorf("%w: include %q: %w", ErrInvalid, from.Path, err)
		}

		merged.From[name] = from.Path
		if deeper, nested := read.From[name]; nested {
			merged.From[name] = deeper
		}

		if artifact {
			merged.Artifacts[name] = entry
		} else {
			merged.Tools[name] = entry
		}
	}

	return nil
}

// takeSystem adds the programs of the host one include names to merged. Said
// twice the same, a program is said once; said two ways, another file or one
// a host may lack and one it may not, nothing decides between them. A name
// that is another's but for its case is refused here as it is within one file:
// no check of one file sees two.
func takeSystem(merged *Manifest, from Include, read Manifest) error {
	for system, programs := range read.System {
		if merged.System[system] == nil {
			merged.System[system] = map[string]string{}
		}

		if merged.Optional[system] == nil {
			merged.Optional[system] = map[string]bool{}
		}

		for name, file := range programs {
			had, said := merged.System[system][name]
			lacked := read.Optional[system][name]

			switch {
			case said && had != file:
				return fmt.Errorf("%w: include %q: system.%s.%s is %s there, and %s already",
					ErrInvalid, from.Path, system, name, file, had)
			case said && merged.Optional[system][name] != lacked:
				return fmt.Errorf(
					"%w: include %q: system.%s.%s is one a host may lack in one place, and not in the other",
					ErrInvalid,
					from.Path,
					system,
					name,
				)
			case lacked:
				merged.Optional[system][name] = true
			}

			merged.System[system][name] = file
		}

		if err := oneCase(
			fmt.Sprintf("include %q: system.%s", from.Path, system),
			slices.Collect(maps.Keys(merged.System[system])),
		); err != nil {
			return err
		}
	}

	return nil
}

// takeEnvironment adds the environment one include sets to merged. A variable
// set twice to the same value is set once; set two ways, nothing decides between
// them. A directory or a passed variable said twice is said once, where it was
// first.
func takeEnvironment(merged *Manifest, said lists, from Include, read Manifest) error {
	for name, value := range read.Env {
		if had, set := merged.Env[name]; set && had != value {
			return fmt.Errorf("%w: include %q: env.%s is %q there, and %q already",
				ErrInvalid, from.Path, name, value, had)
		}

		if merged.Env == nil {
			merged.Env = map[string]string{}
		}

		merged.Env[name] = value
	}

	if err := takeLocations(merged, from, read); err != nil {
		return err
	}

	for _, name := range read.PassEnv {
		if _, already := said.passed[name]; !already {
			merged.PassEnv = append(merged.PassEnv, name)
			said.passed[name] = struct{}{}
		}
	}

	for _, directory := range read.Path {
		if _, already := said.added[directory]; !already {
			merged.Path = append(merged.Path, directory)
			said.added[directory] = struct{}{}
		}
	}

	return takeHosts(merged, from, read)
}

// takeLocations adds the locations one include names to merged. One named
// twice the same way is one; named two ways, nothing decides between them.
func takeLocations(merged *Manifest, from Include, read Manifest) error {
	for name, where := range read.Locations {
		if had, named := merged.Locations[name]; named && had != where {
			return fmt.Errorf("%w: include %q: locations.%s is %q there, and %q already",
				ErrInvalid, from.Path, name, where, had)
		}

		if merged.Locations == nil {
			merged.Locations = map[string]string{}
		}

		merged.Locations[name] = where
	}

	return nil
}

// takeHosts adds the hosts one include settles for less with to merged. A host
// said twice at one level is said once, with the reason given first; at two
// levels, nothing decides between them.
func takeHosts(merged *Manifest, from Include, read Manifest) error {
	for host, settled := range read.Hosts {
		had, said := merged.Hosts[host]

		switch {
		case said && had.GivesUp != settled.GivesUp:
			return fmt.Errorf("%w: include %q: opt-out: %s is under %s there, and under %s already",
				ErrInvalid, from.Path, host, settled.GivesUp, had.GivesUp)
		case said:
			continue
		}

		if merged.Hosts == nil {
			merged.Hosts = map[string]Host{}
		}

		merged.Hosts[host] = settled
	}

	return nil
}

// errTaken is why a package of an include is not taken as it is.
var errTaken = errors.New("not taken")

// taken refuses a package of an include whose name the manifest being merged
// has already, or that the project takes for a platform the include is not for.
func (m Manifest) taken(own Manifest, from Include, read Manifest, name string) error {
	if _, _, already := m.Package(name); already {
		where := m.From[name]
		if where == "" {
			where = "the manifest itself; an entry that replaces an include's says: overrides = \"" + from.Path + "\""
		}

		return fmt.Errorf("%w: %s is also in %s", errTaken, name, where)
	}

	entry, artifact, _ := read.Package(name)
	if artifact {
		return nil
	}

	for _, target := range entry.For(own.Platforms) {
		if !slices.Contains(read.Platforms, target) {
			return fmt.Errorf("%w: %s is taken for %s, which is not among its platforms", errTaken, name, target)
		}
	}

	return nil
}

// provides is the names the tools of an include provide on each platform of
// the project, without their case.
func provides(include, own Manifest) map[platform.Platform]map[string]struct{} {
	provided := make(map[platform.Platform]map[string]struct{}, len(own.Platforms))

	for _, theirs := range include.Tools {
		for _, target := range theirs.For(own.Platforms) {
			if provided[target] == nil {
				provided[target] = map[string]struct{}{}
			}

			for name := range theirs.Asset(target).Provides {
				provided[target][strings.ToLower(name)] = struct{}{}
			}
		}
	}

	return provided
}

// shares reports whether a tool provides, on a platform of the project, a name
// that a tool of an include provides there. In any case: two that differ by it
// alone are one name, which [Manifest.Clash] then says of them.
func shares(entry Tool, provided map[platform.Platform]map[string]struct{}, own Manifest) bool {
	for _, target := range entry.For(own.Platforms) {
		for name := range entry.Asset(target).Provides {
			if _, theirs := provided[target][strings.ToLower(name)]; theirs {
				return true
			}
		}
	}

	return false
}

// Clash is the error of an effective manifest in which, on one of its
// platforms, two packages provide one name, or a package provides the name of a
// program of the host the manifest runs: nothing decides whose it is. A name
// two tools provide is the one's whose entry overrides the include the other is
// from.
//
// Two names that differ by case alone are one name, on every system.
func (m Manifest) Clash() error {
	for _, target := range m.Platforms {
		if err := m.clashOn(target); err != nil {
			return err
		}
	}

	return nil
}

func (m Manifest) clashOn(target platform.Platform) error {
	// By the name without its case: the tool it is of, and how that tool
	// writes it.
	owners, written := map[string]string{}, map[string]string{}

	for _, tool := range slices.Sorted(maps.Keys(m.Tools)) {
		entry := m.Tools[tool]
		if !slices.Contains(entry.For(m.Platforms), target) {
			continue
		}

		for _, name := range slices.Sorted(maps.Keys(entry.Asset(target).Provides)) {
			folded := strings.ToLower(name)
			other, taken := owners[folded]

			switch {
			case taken && written[folded] != name:
				return fmt.Errorf("%w: on %s, %s of %s and %s of %s differ by case alone, and are one name",
					ErrInvalid, target, written[folded], m.whose(other), name, m.whose(tool))
			case taken && m.overrides(other, tool):
				continue
			case taken && !m.overrides(tool, other):
				return fmt.Errorf("%w: on %s, %s is provided by %s and by %s",
					ErrInvalid, target, name, m.whose(other), m.whose(tool))
			}

			owners[folded], written[folded] = tool, name
		}
	}

	return m.clashWithHost(target, owners, written)
}

// clashWithHost is the error of a program of the host whose name, on a
// platform, a tool provides: owners and written are the tools' names there,
// without their case.
func (m Manifest) clashWithHost(target platform.Platform, owners, written map[string]string) error {
	for _, name := range slices.Sorted(maps.Keys(m.System[target.OS()])) {
		folded := strings.ToLower(name)

		tool, taken := owners[folded]
		if !taken {
			continue
		}

		if written[folded] != name {
			return fmt.Errorf("%w: on %s, %s of %s and system.%s.%s differ by case alone, and are one name",
				ErrInvalid, target, written[folded], m.whose(tool), target.OS(), name)
		}

		return fmt.Errorf("%w: on %s, %s is provided by %s, and is system.%s.%s, a program of the host",
			ErrInvalid, target, name, m.whose(tool), target.OS(), name)
	}

	return nil
}

// overrides reports whether the entry of the tool winner overrides the include
// the tool loser is from.
func (m Manifest) overrides(winner, loser string) bool {
	include, included := m.From[loser]

	return included && m.Tools[winner].Overrides == include
}

// whose names a tool, with the include it is from.
func (m Manifest) whose(tool string) string {
	if include, included := m.From[tool]; included {
		return tool + " (of " + include + ")"
	}

	return tool
}
