package cli

import (
	"context"
	"flag"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/forkcloser/hermetic/internal/github"
	"github.com/forkcloser/hermetic/internal/manifest"
	"github.com/forkcloser/hermetic/internal/platform"
	"github.com/forkcloser/hermetic/internal/resolve"
	"github.com/forkcloser/hermetic/internal/textfile"
)

// anywhere parses a command's arguments with its flags written before, between
// or after the others, and returns those that are not flags.
func (a App) anywhere(command string, arguments []string, define func(*flag.FlagSet)) ([]string, error) {
	set := a.flagSet(command)
	define(set)

	var rest []string

	for len(arguments) > 0 {
		if err := set.Parse(arguments); err != nil {
			return nil, errUsage
		}

		if set.NArg() == 0 {
			break
		}

		rest, arguments = append(rest, set.Arg(0)), set.Args()[1:]
	}

	return rest, nil
}

// asked is what the command line of add says.
type asked struct {
	repository, version string
	name, signer, ref   string
	// exclude is the platforms the tool is not for, each with the reason.
	exclude map[string]string
	optOut  map[string]string
	// platformOptOut is the protections given up for one platform, by the
	// platform's name.
	platformOptOut map[string]map[string]string
	// address is the https URL of the file, when add is given one and no
	// repository; artifact, that it is a file the project never runs, and
	// extract that it is unpacked.
	address           string
	artifact, extract bool
	// evidence is what the owner says the publisher of a file at an address
	// offers, its addresses as given.
	evidence manifest.Authenticity
}

// giveUp reads what --opt-out says into the maps of what is asked: a
// protection given up for the tool, or for one of its platforms, and why.
func (a asked) giveUp(value string) error {
	what, why, _ := strings.Cut(value, "=")
	protection, target, scoped := strings.Cut(what, "@")

	switch {
	case slices.Contains(manifest.PlatformProtections(), protection):
		if !scoped || strings.TrimSpace(why) == "" {
			return fmt.Errorf("%w: --opt-out %s is given up for a platform, and says why: --opt-out"+
				" %s@<platform>=\"<why>\"", errUsage, protection, protection)
		}

		if a.platformOptOut[target] == nil {
			a.platformOptOut[target] = map[string]string{}
		}

		a.platformOptOut[target][protection] = why
	case scoped:
		return fmt.Errorf("%w: --opt-out %s: for one platform, a tool gives up one of %s",
			errUsage, what, strings.Join(manifest.PlatformProtections(), ", "))
	case slices.Contains(manifest.HostProtections(), protection):
		return fmt.Errorf("%w: --opt-out %s: what is given up with a host is said in the manifest, once for "+
			"the project: [opt-out.%s], then \"<host>\" = \"<why>\"", errUsage, protection, protection)
	case !slices.Contains(manifest.Protections(), protection):
		return fmt.Errorf("%w: --opt-out gives up one of %s, and %q is none",
			errUsage, strings.Join(manifest.Protections(), ", "), protection)
	case strings.TrimSpace(why) == "":
		return fmt.Errorf("%w: --opt-out %s says why: --opt-out %s=\"<why>\"", errUsage, protection, protection)
	default:
		a.optOut[protection] = why
	}

	return nil
}

// readAdd reads the command line of add.
func (a App) readAdd(arguments []string) (asked, error) {
	read := asked{
		optOut: map[string]string{}, exclude: map[string]string{}, platformOptOut: map[string]map[string]string{},
	}

	var bad error

	rest, err := a.anywhere("add", arguments, func(set *flag.FlagSet) {
		set.StringVar(&read.name, "name", "", "the tool's name in the project")
		set.StringVar(&read.signer, "signer", "", "a signing workflow trusted outside the repository")
		set.Func("exclude", "a platform the tool is not for, and why: <platform>=<why>", func(value string) error {
			target, why, _ := strings.Cut(value, "=")
			if strings.TrimSpace(why) == "" {
				bad = fmt.Errorf("%w: --exclude says why: --exclude %s=\"<why>\"", errUsage, target)
			}

			read.exclude[target] = why

			return bad
		})
		set.StringVar(&read.ref, "ref", "", "the ref releases are built from, when not the release's tag")
		addressed(set, &read)
		set.Func("opt-out", "a protection given up, and why: <protection>=<why>, or for one platform:"+
			" <protection>@<platform>=<why>", func(value string) error {
			if err := read.giveUp(value); err != nil {
				bad = err
			}

			return bad
		})
	})

	switch {
	case bad != nil:
		return asked{}, bad
	case err != nil || len(rest) != 1:
		return asked{}, errUsage
	}

	if strings.HasPrefix(rest[0], "https://") {
		read.address = rest[0]

		return read.checkedAt()
	}

	if read.artifact || read.extract || read.version != "" ||
		len(manifest.Tool{Authenticity: read.evidence}.Evidence()) > 0 {
		return asked{}, fmt.Errorf("%w: --artifact, --extract, --version and the flags that name evidence are for"+
			" a file at an https address; a repository's version is written <owner>/<repository>@<version>", errUsage)
	}

	read.repository, read.version, _ = strings.Cut(rest[0], "@")

	if !github.Repository(read.repository) {
		return asked{}, fmt.Errorf(
			"%w: add takes a repository of GitHub, <owner>/<repository>, or the https address of a file, and %q"+
				" is neither", errUsage, read.repository,
		)
	}

	if read.name == "" {
		_, name, _ := strings.Cut(read.repository, "/")
		read.name = strings.ToLower(name)
	}

	return read, nil
}

// addressed defines the flags of add for a file at an address.
func addressed(set *flag.FlagSet, read *asked) {
	minisign, openPGP := &manifest.Minisign{}, &manifest.OpenPGP{}

	set.BoolVar(&read.artifact, "artifact", false, "a file the project uses and never runs")
	set.BoolVar(&read.extract, "extract", false, "unpack the artifact")
	set.StringVar(&read.version, "version", "", "the version the address is of")

	named := func(into *string, evidence func()) func(string) error {
		return func(value string) error {
			*into = value

			evidence()

			return nil
		}
	}
	minisigned := func() { read.evidence.Minisign = minisign }
	signed := func() { read.evidence.OpenPGP = openPGP }

	set.Func("minisign-signature", "where a minisign signature of the file is",
		named(&minisign.Signature, minisigned))
	set.Func("minisign-checksums", "a file of checksums the minisign signature signs",
		named(&minisign.Checksums, minisigned))
	set.Func("minisign-key", "the publisher's minisign public key", named(&minisign.Key, minisigned))
	set.Func("openpgp-signature", "where a detached OpenPGP signature is", named(&openPGP.Signature, signed))
	set.Func("openpgp-checksums", "a file of checksums, signed or clearsigned",
		named(&openPGP.Checksums, signed))
	set.Func("openpgp-key", "where the publisher's OpenPGP key block is", named(&openPGP.Key, signed))
	set.Func("fingerprint", "the fingerprint of the OpenPGP key", named(&openPGP.Fingerprint, signed))
}

// checkedAt checks the command line of add for a file at an address.
func (a asked) checkedAt() (asked, error) {
	refuse := func(format string, args ...any) (asked, error) {
		return asked{}, fmt.Errorf("%w: %s", errUsage, fmt.Sprintf(format, args...))
	}

	_, givenUp := a.optOut[manifest.OptOutAuthenticity]

	switch {
	case strings.ContainsAny(a.address, "?#{} "):
		return refuse("the address of a file is its path alone, with no query, and %q is not", a.address)
	case a.signer != "" || a.ref != "":
		return refuse("--signer and --ref are for a repository of GitHub")
	case a.version != "" && !strings.Contains(a.address, a.version):
		return refuse("--version is written in the address, and %s is not in %s", a.version, a.address)
	case a.artifact && a.name == "":
		return refuse("an artifact is named: --name <name>")
	case a.artifact && len(a.exclude) > 0:
		return refuse("an artifact is the same file on every platform: --exclude is for a tool")
	case a.artifact && len(a.platformOptOut) > 0:
		return refuse("an artifact is the same file on every platform, and none runs it: a platform's --opt-out is" +
			" for a tool")
	case !a.artifact && a.extract:
		return refuse("--extract is for an artifact: a tool's file is unpacked as its name says")
	case !a.artifact && a.version == "":
		return refuse("a tool has a version, written in its address: --version <version>")
	case len(manifest.Tool{Authenticity: a.evidence}.Evidence()) == 0 && !givenUp:
		return refuse("nothing says who published %s: name its evidence (--minisign-signature or"+
			" --minisign-checksums with --minisign-key; --openpgp-signature or --openpgp-checksums with"+
			" --openpgp-key and --fingerprint), or give it up: --opt-out %s=\"<why>\"",
			a.address, manifest.OptOutAuthenticity)
	}

	return a, nil
}

// givenUpFor writes into a tool's entry what the command line gives up for
// one platform: each is a platform the tool is described for.
func (a asked) givenUpFor(entry *manifest.Tool, described []platform.Platform) error {
	for name, optOuts := range a.platformOptOut {
		target, err := platform.Parse(name)
		if err != nil || !slices.Contains(described, target) {
			return fmt.Errorf("%w: --opt-out gives up for a platform the tool is described for, and %q is none",
				errUsage, name)
		}

		if entry.Platform == nil {
			entry.Platform = map[platform.Platform]manifest.Override{}
		}

		differs := entry.Platform[target]
		differs.OptOut = optOuts
		entry.Platform[target] = differs
	}

	return nil
}

// excluded is the platforms the command line says the tool is not for: each
// one of the project's, and not all of them.
func (a asked) excluded(project []platform.Platform) (map[platform.Platform]string, error) {
	excluded := make(map[platform.Platform]string, len(a.exclude))

	for name, why := range a.exclude {
		target, err := platform.Parse(name)
		if err != nil || !slices.Contains(project, target) {
			return nil, fmt.Errorf("%w: --exclude names a platform of the project, and %q is none", errUsage, name)
		}

		excluded[target] = why
	}

	if len(excluded) > 0 && len(excluded) == len(project) {
		return nil, fmt.Errorf("%w: --exclude leaves none of the project's platforms", errUsage)
	}

	return excluded, nil
}

func (a App) add(ctx context.Context, arguments []string) error {
	read, err := a.readAdd(arguments)
	if err != nil {
		return err
	}

	if read.address != "" {
		return a.addAt(ctx, read)
	}

	opened, err := a.open(false)
	if err != nil {
		return err
	}

	done, err := writing(ctx, opened.settings.Root.Writing(opened.project.Repository, opened.project.Dir))
	if err != nil {
		return err
	}

	defer done()

	content, err := textfile.Read(opened.project.ManifestPath())
	if err != nil {
		return fmt.Errorf("read the manifest: %w", err)
	}

	from, err := manifest.Parse(content)
	if err != nil {
		return fmt.Errorf("%s: %w", opened.project.ManifestPath(), err)
	}

	// Among the project's packages, an include's as much as its own.
	if _, _, found := opened.project.Manifest.Package(read.name); found {
		return fmt.Errorf("%w: the project already has a tool named %s; to add this one under another: --name <name>",
			errUsage, read.name)
	}

	if _, found := from.Tools[read.name]; found {
		return fmt.Errorf("%w: the project already has a tool named %s; to add this one under another: --name <name>",
			errUsage, read.name)
	}

	excluded, err := read.excluded(from.Platforms)
	if err != nil {
		return err
	}

	resolver := a.resolver(opened)

	added, err := resolver.Describe(ctx, resolve.Wanted{
		Name:       read.name,
		Repository: read.repository,
		Version:    read.version,
		Signer:     read.signer,
		Ref:        read.ref,
		OptOut:     read.optOut,
		Platforms:  manifest.Tool{Excluded: excluded}.For(from.Platforms),
		Cooldown: from.CooldownOf(
			resolver.Origin(manifest.Tool{Source: resolver.GitHub.Download(read.repository, "", "")}),
		),
	})
	if err != nil {
		return err
	}

	added.Tool.Excluded = excluded

	if err = read.givenUpFor(&added.Tool, added.Tool.For(from.Platforms)); err != nil {
		return err
	}

	changed, err := manifest.Add(content, read.name, added.Tool)
	if err != nil {
		return err
	}

	if err = clash(opened.project.Manifest, read.name, added.Tool); err != nil {
		return err
	}

	updated, err := locked(ctx, opened, resolver, read.name, changed)
	if err != nil {
		return err
	}

	a.added(read.name, added, resolver, updated)

	return nil
}

// locked writes the project's manifest as add changed it, with its lock, and
// returns the manifest. The version of the package added is taken as it is: its
// cooldown was applied in choosing it, or given up by naming it.
func locked(
	ctx context.Context,
	opened session,
	resolver resolve.Resolver,
	name string,
	changed []byte,
) (manifest.Manifest, error) {
	updated, err := manifest.Parse(changed)
	if err != nil {
		return manifest.Manifest{}, fmt.Errorf("%s: %w", opened.project.ManifestPath(), err)
	}

	lock, err := resolver.Lock(ctx, updated, previousLock(opened.project),
		resolve.Allowed{Young: map[string]bool{name: true}})
	if err != nil {
		return manifest.Manifest{}, err
	}

	// The manifest first, as update does.
	if err = replace(opened.project.ManifestPath(), changed); err != nil {
		return manifest.Manifest{}, err
	}

	return updated, replace(opened.project.LockPath(), lock.Render())
}

// clash refuses a tool whose programs are, in the project as it is with what it
// includes, another package's or the host's: written, the entry would leave a
// project that runs nothing.
func clash(effective manifest.Manifest, name string, entry manifest.Tool) error {
	effective.Tools = maps.Clone(effective.Tools)
	if effective.Tools == nil {
		effective.Tools = map[string]manifest.Tool{}
	}

	effective.Tools[name] = entry

	if err := effective.Clash(); err != nil {
		return fmt.Errorf("%w; nothing is written", err)
	}

	return nil
}

// added says what add wrote, and what its owner trusted by it.
func (a App) added(name string, added resolve.Added, resolver resolve.Resolver, from manifest.Manifest) {
	cooldown := from.CooldownOf(resolver.Origin(added.Tool))

	a.sayf("%s %s, published %s ago\n",
		name, added.Tool.Version, resolve.Period(resolver.Age(added.Published.Since)))
	a.sayf("  from      %s (GitHub's repository %d, owner %d)\n",
		added.Source.Name, added.Source.ID, added.Source.OwnerID)
	a.sayf("  provides  %s\n", strings.Join(slices.Sorted(maps.Keys(added.Tool.Provides)), ", "))

	for _, kind := range slices.Sorted(maps.Keys(added.Signers)) {
		a.sayf("  %s  signed by %s\n", kind, added.Signers[kind])
	}

	for _, each := range added.Tool.GivenUp() {
		a.sayf("  gives up  %s: %s\n", each, each.Reason)
	}

	// What no name said and no program's header can: a script, or the C
	// library a program was linked against, is the owner's to look at.
	files := map[string][]string{}
	for target, file := range added.Unnamed {
		files[file] = append(files[file], target.String())
	}

	for _, file := range slices.Sorted(maps.Keys(files)) {
		slices.Sort(files[file])
		a.sayf("  guessed   %s is for %s: its name says no architecture\n",
			file, strings.Join(files[file], ", "))
	}

	if resolver.Age(added.Published.Since) < cooldown {
		a.report(fmt.Sprintf("%s %s is inside the cooldown of %s; taken, as named",
			name, added.Tool.Version, resolve.Period(cooldown)))
	}

	if added.Waiting != nil {
		a.report(waiting(name, *added.Waiting, cooldown, resolver))
	}
}

func (a App) remove(ctx context.Context, arguments []string) error {
	rest, err := a.flags("remove", arguments, nil)
	if err != nil || len(rest) != 1 {
		return errUsage
	}

	opened, err := a.open(false)
	if err != nil {
		return err
	}

	done, err := writing(ctx, opened.settings.Root.Writing(opened.project.Repository, opened.project.Dir))
	if err != nil {
		return err
	}

	defer done()

	if err = opened.project.Frozen(rest[0]); err != nil {
		return err
	}

	// It is taken out of the manifest that has it.
	opened.project, _ = opened.project.In(opened.project.Manifest.From[rest[0]])

	content, err := textfile.Read(opened.project.ManifestPath())
	if err != nil {
		return fmt.Errorf("read the manifest: %w", err)
	}

	from, err := manifest.Parse(content)
	if err != nil {
		return fmt.Errorf("%s: %w", opened.project.ManifestPath(), err)
	}

	if _, _, found := from.Package(rest[0]); !found {
		return fmt.Errorf("%w: the project has no tool and no artifact named %s", ErrUnknown, rest[0])
	}

	changed, err := manifest.Remove(content, rest[0])
	if err != nil {
		return err
	}

	updated, err := manifest.Parse(changed)
	if err != nil {
		return fmt.Errorf("%s: %w", opened.project.ManifestPath(), err)
	}

	// What stays is kept as locked when the lock is current, and resolved as
	// lock would otherwise.
	lock, err := a.resolver(opened).Lock(ctx, updated, previousLock(opened.project), resolve.Allowed{})
	if err != nil {
		return err
	}

	if err = replace(opened.project.ManifestPath(), changed); err != nil {
		return err
	}

	return replace(opened.project.LockPath(), lock.Render())
}

// addAt adds a tool, or an artifact, from the address of its file: a publisher
// that lists nothing, so that what vouches for the file is its owner's to name.
func (a App) addAt(ctx context.Context, read asked) error {
	opened, err := a.open(false)
	if err != nil {
		return err
	}

	done, err := writing(ctx, opened.settings.Root.Writing(opened.project.Repository, opened.project.Dir))
	if err != nil {
		return err
	}

	defer done()

	content, err := textfile.Read(opened.project.ManifestPath())
	if err != nil {
		return fmt.Errorf("read the manifest: %w", err)
	}

	from, err := manifest.Parse(content)
	if err != nil {
		return fmt.Errorf("%s: %w", opened.project.ManifestPath(), err)
	}

	resolver := a.resolver(opened)

	entry, err := read.entryAt(ctx, resolver, from)
	if err != nil {
		return err
	}

	// A tool no name was given holds one program, which names it.
	if read.name == "" {
		read.name = slices.Sorted(maps.Keys(entry.Provides))[0]
	}

	// Among the project's packages, an include's as much as its own.
	if _, _, found := opened.project.Manifest.Package(read.name); found {
		return fmt.Errorf(
			"%w: the project already has a tool or an artifact named %s; to add this one under another:"+
				" --name <name>", errUsage, read.name,
		)
	}

	var changed []byte

	if read.artifact {
		changed, err = manifest.AddArtifact(content, read.name, entry, read.extract)
	} else if err = clash(opened.project.Manifest, read.name, entry); err == nil {
		changed, err = manifest.Add(content, read.name, entry)
	}

	if err != nil {
		return err
	}

	updated, err := locked(ctx, opened, resolver, read.name, changed)
	if err != nil {
		return err
	}

	a.addedAt(read, updated)

	return nil
}

// entryAt is the entry of what the command line asks for at an address. A tool
// no name was given is named after the one program it holds.
func (a asked) entryAt(ctx context.Context, resolver resolve.Resolver, from manifest.Manifest) (manifest.Tool, error) {
	evidence := resolver.EvidenceAt(a.evidence, a.address, a.version)

	if a.artifact {
		source, tag := resolver.SourceAt(a.address, a.version)

		return manifest.Tool{
			Source: source, Version: a.version, Tag: tag, OptOut: a.optOut, Authenticity: evidence,
		}, nil
	}

	excluded, err := a.excluded(from.Platforms)
	if err != nil {
		return manifest.Tool{}, err
	}

	entry, err := resolver.DescribeAt(ctx, resolve.At{
		Address: a.address, Name: a.name, Version: a.version, OptOut: a.optOut, Authenticity: evidence,
		Platforms: manifest.Tool{Excluded: excluded}.For(from.Platforms),
	})
	if err != nil {
		return manifest.Tool{}, err
	}

	entry.Excluded = excluded

	if a.name == "" {
		programs := slices.Sorted(maps.Keys(entry.Provides))
		if len(programs) != 1 || len(entry.Platform) > 0 {
			return manifest.Tool{}, fmt.Errorf(
				"%w: %s holds no one program to name the tool after (%s); name it: --name <name>",
				errUsage, a.address, strings.Join(programs, ", "),
			)
		}
	}

	if err = a.givenUpFor(&entry, entry.For(from.Platforms)); err != nil {
		return manifest.Tool{}, err
	}

	return entry, nil
}

// addedAt says what add wrote for a file at an address.
func (a App) addedAt(read asked, from manifest.Manifest) {
	entry, _, _ := from.Package(read.name)

	fmt.Fprintln(a.Stdout, strings.TrimSpace(read.name+" "+entry.Version))
	a.sayf("  from      %s\n", entry.Source)

	switch {
	case !read.artifact:
		a.sayf("  provides  %s\n", strings.Join(slices.Sorted(maps.Keys(entry.Provides)), ", "))
	case read.extract:
		fmt.Fprintln(a.Stdout, "  artifact  extracted, and never run")
	default:
		fmt.Fprintln(a.Stdout, "  artifact  kept as the file it is, and never run")
	}

	for _, kind := range entry.Evidence() {
		a.sayf("  %s  verified, by the key named\n", kind)
	}

	for _, each := range entry.GivenUp() {
		a.sayf("  gives up  %s: %s\n", each, each.Reason)
	}
}
