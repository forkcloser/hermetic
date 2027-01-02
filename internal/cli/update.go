package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/forkcloser/hermetic/internal/manifest"
	"github.com/forkcloser/hermetic/internal/project"
	"github.com/forkcloser/hermetic/internal/resolve"
	"github.com/forkcloser/hermetic/internal/textfile"
	"github.com/forkcloser/hermetic/internal/verify"
)

// errNoVersion is the error for an update of what has no version.
var errNoVersion = errors.New("nothing to update")

// wanted is one tool or artifact an update is asked for, and the version when
// one is named.
type wanted struct {
	name, version string
}

// targets reads what an update names, "<name>" or "<name>@<version>"; every
// tool and artifact of the manifest when it names none.
func targets(named []string, from manifest.Manifest) ([]wanted, error) {
	if len(named) == 0 {
		var all []wanted

		for _, name := range from.Packages() {
			// An artifact with no version is one file, which nothing updates.
			if entry, _, _ := from.Package(name); entry.Version != "" {
				all = append(all, wanted{name: name})
			}
		}

		return all, nil
	}

	asked := make([]wanted, 0, len(named))

	for _, each := range named {
		name, version, _ := strings.Cut(each, "@")

		entry, _, found := from.Package(name)

		switch {
		case !found:
			return nil, fmt.Errorf("%w: the project has no tool and no artifact named %s", ErrUnknown, name)
		case entry.Version == "":
			return nil, fmt.Errorf("%w: %s has no version: its source is one file, which nothing updates",
				errNoVersion, name)
		}

		if slices.ContainsFunc(asked, func(other wanted) bool { return other.name == name }) {
			return nil, fmt.Errorf("%w: %s is named twice", errUsage, name)
		}

		asked = append(asked, wanted{name: name, version: version})
	}

	return asked, nil
}

// updating is one run of update: the manifest as it is being rewritten, and the
// decisions the command line made.
type updating struct {
	app      App
	resolver resolve.Resolver
	from     manifest.Manifest
	// content is the manifest's bytes, with the versions changed so far.
	content []byte
	allowed resolve.Allowed
	// noCooldown and explicit are what the command line said: take what is
	// inside the cooldown, and which tools.
	noCooldown, explicit bool
	// acceptSigner is whether a workflow that signs in place of the one the
	// manifest trusts is written there, the source being the same.
	acceptSigner bool
	changes      []string
}

// forTools refuses a flag that gives a protection up for the tools it is said
// with, when it is said with none: it would give it up for every tool.
func forTools(option, tools string, said bool, named []string) error {
	if !said || len(named) > 0 {
		return nil
	}

	return fmt.Errorf("%w: %s takes the tools it is for: hermetic update %s %s", errUsage, option, option, tools)
}

func (a App) update(ctx context.Context, arguments []string) error {
	offline, downgrade, replaced, noCooldown, acceptSigner := false, false, false, false, false

	named, err := a.flags("update", arguments, func(set *flag.FlagSet) {
		offlineFlag(set, &offline)
		set.BoolVar(&downgrade, "allow-downgrade", false, "take a version older than the one locked")
		set.BoolVar(&replaced, "allow-replaced", false,
			"resolve the tools named again, and take a file their publisher replaced for the version locked")
		set.BoolVar(&noCooldown, "no-cooldown", false, "take the latest version, however recent")
		set.BoolVar(&acceptSigner, "accept-signer", false, "trust the workflow that now signs for the same source")
	})
	if err != nil {
		return errUsage
	}

	if err = errors.Join(
		forTools("--allow-replaced", "<tool>@<version>…", replaced, named),
		forTools("--accept-signer", "<tool>…", acceptSigner, named),
	); err != nil {
		return err
	}

	opened, err := a.open(offline)
	if err != nil {
		return err
	}

	done, err := writing(ctx, opened.settings.Root.Writing(opened.project.Repository, opened.project.Dir))
	if err != nil {
		return err
	}

	defer done()

	said := updateFlags{downgrade, replaced, noCooldown, acceptSigner}

	if err = unfrozen(opened.project, named); err != nil {
		return err
	}

	// A package is updated in the manifest that has it, and that manifest's
	// lock with it; with none named, every manifest of the project is.
	for _, unit := range opened.project.Units {
		within, _ := opened.project.In(unit.Include)

		theirs := slices.DeleteFunc(slices.Clone(named), func(asked string) bool {
			name, _, _ := strings.Cut(asked, "@")

			return opened.project.Manifest.From[name] != unit.Include
		})

		if len(theirs) == 0 && len(named) > 0 {
			continue
		}

		if unit.Frozen {
			a.report(unit.Include + " is frozen: its packages are left as they are")

			continue
		}

		opened.project = within

		if err = a.updateLocked(ctx, opened, theirs, said); err != nil {
			return within.Named(err)
		}
	}

	return nil
}

// unfrozen refuses a package named that an include holds as it is.
func unfrozen(of project.Project, named []string) error {
	for _, asked := range named {
		name, _, _ := strings.Cut(asked, "@")

		if err := of.Frozen(name); err != nil {
			return err
		}
	}

	return nil
}

// updateFlags is what the command line said of an update.
type updateFlags struct {
	downgrade, replaced, noCooldown, acceptSigner bool
}

// updateLocked is update once it is the one writer of the project's lock.
func (a App) updateLocked(ctx context.Context, opened session, named []string, said updateFlags) error {
	// Read under the lock: the manifest another update just rewrote, not the one
	// found before waiting for it.
	content, err := textfile.Read(opened.project.ManifestPath())
	if err != nil {
		return fmt.Errorf("read the manifest: %w", err)
	}

	from, err := manifest.Parse(content)
	if err != nil {
		return fmt.Errorf("%s: %w", opened.project.ManifestPath(), err)
	}

	asked, err := targets(named, from)
	if err != nil {
		return err
	}

	run := updating{
		app: a, resolver: a.resolver(opened), from: from, content: content,
		allowed: resolve.Allowed{
			Young: map[string]bool{}, Downgrade: map[string]bool{}, Replaced: map[string]bool{},
		},
		noCooldown: said.noCooldown, explicit: len(named) > 0, acceptSigner: said.acceptSigner,
	}

	for _, each := range asked {
		run.allowed.Downgrade[each.name] = said.downgrade
		run.allowed.Replaced[each.name] = said.replaced

		if err = run.tool(ctx, each); err != nil {
			return err
		}
	}

	updated, err := manifest.Parse(run.content)
	if err != nil {
		return fmt.Errorf("%s: %w", opened.project.ManifestPath(), err)
	}

	lock, err := relocked(ctx, run.resolver, opened.project, updated, run.allowed)
	if errors.Is(err, verify.ErrIdentity) && !said.acceptSigner {
		return fmt.Errorf("%w; when the publisher changed the workflow that signs, and the source repository "+
			"is the same: hermetic update --accept-signer <tool>", err)
	}

	if err != nil {
		return err
	}

	// The manifest first: stopped between the two, the project is stale, which
	// hermetic lock resolves; the other way round, the lock would say what no
	// manifest decided.
	if len(run.changes) > 0 {
		if err = replace(opened.project.ManifestPath(), run.content); err != nil {
			return err
		}
	}

	if err = replace(opened.project.LockPath(), lock.Render()); err != nil {
		return err
	}

	for _, change := range run.changes {
		a.sayf("%s\n", change)
	}

	return nil
}

// latest is the version a tool nobody named a version for is updated to, and
// empty when it is left as it is, which is said. Later reports whether it is a
// later one than the entry's, which the cooldown was applied to.
func (u *updating) latest(
	ctx context.Context,
	name string,
	entry manifest.Tool,
	cooldown time.Duration,
) (target string, later bool, err error) {
	effective := cooldown
	if u.noCooldown {
		effective = 0
	}

	latest, err := u.resolver.Latest(ctx, name, entry, effective)

	// Among every tool, one whose versions are not listed is said and left
	// as it is; named, it is the failure of what was asked.
	if (errors.Is(err, resolve.ErrUnlisted) || errors.Is(err, resolve.ErrUndated)) && !u.explicit {
		u.app.report(fmt.Sprintf("%s %s: %v", name, entry.Version, err))

		return "", false, nil
	}

	if err != nil {
		return "", false, err
	}

	if latest.Waiting != nil {
		u.app.report(waiting(name, *latest.Waiting, cooldown, u.resolver))
	}

	switch {
	case latest.Take != nil:
		return latest.Take.Version, true, nil
	case u.acceptSigner:
		// Nothing newer, and its signer is still asked about.
		return entry.Version, false, nil
	default:
		u.app.report(atLatest(name, entry.Version, latest, effective, u.resolver))

		return "", false, nil
	}
}

// atLatest is what is said of a tool no update moves. One at a version that
// is not for general use is not told it is at the latest while a later one of
// that kind is released: an update takes versions for general use alone, and
// hermetic reads as a pre-release what a publisher may mean as a date or a
// revision (2026-10-01, 1.2.3-1).
//
// The later one is held to the cooldown as one an update takes is: the command
// that takes a version by name gives the cooldown up. One inside it is said
// with its age and no command, and one nothing dates is said to be so.
func atLatest(name, current string, latest resolve.Latest, cooldown time.Duration, resolver resolve.Resolver) string {
	if latest.Later == nil && latest.LaterWaiting == nil {
		return fmt.Sprintf("%s %s is the latest", name, current)
	}

	said := fmt.Sprintf("%s %s is not for general use (a pre-release, by its name or its publisher's word), "+
		"and no later version is: an update takes none.", name, current)

	if later := latest.Later; later != nil {
		undated := ""
		if later.Since.IsZero() && cooldown > 0 {
			undated = fmt.Sprintf(", and nothing dates it, so the cooldown of %s cannot be checked",
				resolve.Period(cooldown))
		}

		said += fmt.Sprintf(" %s is later%s; to take it: hermetic update %s@%s",
			later.Version, undated, name, later.Version)
	}

	if held := latest.LaterWaiting; held != nil {
		if latest.Later != nil {
			said += "."
		}

		said += fmt.Sprintf(" %s is later, published %s ago, inside the cooldown of %s until %s",
			held.Version, resolve.Period(resolver.Age(held.Since)), resolve.Period(cooldown),
			held.Since.Add(cooldown).UTC().Format(time.RFC3339))
	}

	return said
}

// tool decides the version one tool is updated to, and writes it in the
// manifest's bytes.
func (u *updating) tool(ctx context.Context, asked wanted) error {
	entry, _, _ := u.from.Package(asked.name)
	cooldown := u.from.CooldownOf(u.resolver.Origin(entry))
	// The cooldown is given up by naming the version or by the flag, or was
	// applied to the later version found: locking does not ask again. It asks
	// for the entry's own version, kept to ask about its signer: nobody named
	// that one here.
	target, decided := asked.version, asked.version != "" || u.noCooldown

	if target == "" {
		found, later, err := u.latest(ctx, asked.name, entry, cooldown)
		if err != nil || found == "" {
			return err
		}

		target, decided = found, decided || later
	}

	changed, err := manifest.SetVersion(u.content, asked.name, target)
	if err != nil {
		return err
	}

	if decided {
		u.allowed.Young[asked.name] = true
	}

	if target != entry.Version {
		rewritten, err := manifest.Parse(changed)
		if err != nil {
			return fmt.Errorf("%s: %w", asked.name, err)
		}

		u.content = changed
		u.changes = append(u.changes, fmt.Sprintf("%s %s → %s", asked.name, entry.Version, target))
		entry, _, _ = rewritten.Package(asked.name)
	}

	if u.acceptSigner {
		if err := u.signers(ctx, asked.name, entry); err != nil {
			return err
		}
	}

	// What locking holds to the cooldown is not said to be taken.
	if !decided {
		return nil
	}

	return u.young(ctx, asked.name, entry, cooldown)
}

// signers writes in the manifest's bytes the workflow that signs each kind of a
// tool's evidence, where it is no longer the one the entry trusts and the
// source is the same; it says each, old and new.
func (u *updating) signers(ctx context.Context, name string, entry manifest.Tool) error {
	signing, err := u.resolver.Signers(ctx, entry, entry.For(u.from.Platforms)[0])
	if err != nil {
		return fmt.Errorf("%s %s: %w", name, entry.Version, err)
	}

	trusted := map[string]string{}

	if who := entry.Authenticity.Attestation; who != nil {
		trusted[manifest.EvidenceAttestation] = who.Signer.Workflow
	}

	if signed := entry.Authenticity.Sigstore; signed != nil {
		trusted[manifest.EvidenceSigstore] = signed.Signer.Workflow
	}

	for _, kind := range slices.Sorted(maps.Keys(signing)) {
		if signing[kind] == trusted[kind] {
			continue
		}

		if u.content, err = manifest.SetSigner(u.content, name, kind, signing[kind]); err != nil {
			return err
		}

		u.changes = append(
			u.changes,
			fmt.Sprintf(
				"%s %s: %s is signed by %s, and was by %s",
				name,
				entry.Version,
				kind,
				signing[kind],
				trusted[kind],
			),
		)
	}

	return nil
}

// young says of a version taken inside the cooldown that it is, and of one whose
// age nothing tells that nothing does.
func (u *updating) young(ctx context.Context, name string, entry manifest.Tool, cooldown time.Duration) error {
	if cooldown == 0 {
		return nil
	}

	since, dated, err := u.resolver.Since(ctx, entry)

	switch {
	case err != nil:
		return fmt.Errorf("%s %s: %w", name, entry.Version, err)
	case !dated:
		u.app.report(
			fmt.Sprintf("%s %s: hermetic cannot tell when %s published it; taken, the cooldown of %s unchecked",
				name, entry.Version, u.resolver.Origin(entry), resolve.Period(cooldown)),
		)
	case u.resolver.Age(since) < cooldown:
		u.app.report(fmt.Sprintf("%s %s was published %s ago, inside the cooldown of %s; taken",
			name, entry.Version, resolve.Period(u.resolver.Age(since)), resolve.Period(cooldown)))
	}

	return nil
}

// waiting says of a version inside the cooldown when it is taken.
func waiting(name string, found resolve.Published, cooldown time.Duration, resolver resolve.Resolver) string {
	return fmt.Sprintf("%s %s was published %s ago, inside the cooldown of %s; it is taken from %s",
		name, found.Version, resolve.Period(resolver.Age(found.Since)), resolve.Period(cooldown),
		found.Since.Add(cooldown).UTC().Format(time.RFC3339))
}

func (a App) outdated(ctx context.Context, arguments []string) error {
	offline := false

	rest, err := a.flags("outdated", arguments, func(set *flag.FlagSet) { offlineFlag(set, &offline) })
	if err != nil || len(rest) != 0 {
		return errUsage
	}

	opened, err := a.open(offline)
	if err != nil {
		return err
	}

	resolver := a.resolver(opened)

	// Each package under the cooldown of the manifest that has it.
	for _, unit := range opened.project.Units {
		if err = a.outdatedIn(ctx, resolver, opened.project, unit); err != nil {
			return err
		}
	}

	return nil
}

// outdatedIn says, of each package the project takes from one of its manifests,
// whether a later version is published.
func (a App) outdatedIn(
	ctx context.Context,
	resolver resolve.Resolver,
	found project.Project,
	unit project.Unit,
) error {
	from := unit.Manifest

	for _, name := range from.Packages() {
		entry, _, _ := from.Package(name)
		if _, _, taken := found.Manifest.Package(
			name,
		); entry.Version == "" || !taken ||
			found.Manifest.From[name] != unit.Include {
			continue
		}

		cooldown := from.CooldownOf(resolver.Origin(entry))

		// Whose it is to move, when it is not the project's.
		whose := ""
		if unit.Frozen {
			whose = "; of " + unit.Include + ", frozen"
		}

		latest, err := resolver.Latest(ctx, name, entry, cooldown)
		if errors.Is(err, resolve.ErrUnlisted) || errors.Is(err, resolve.ErrUndated) {
			a.sayf("%s %s: %v%s\n", name, entry.Version, err, whose)

			continue
		}

		if err != nil {
			return err
		}

		switch {
		case latest.Take == nil:
			a.sayf("%s%s\n", atLatest(name, entry.Version, latest, cooldown, resolver), whose)
		case latest.Take.Since.IsZero():
			a.sayf("%s %s → %s%s\n", name, entry.Version, latest.Take.Version, whose)
		default:
			a.sayf("%s %s → %s, published %s ago%s\n",
				name, entry.Version, latest.Take.Version, resolve.Period(resolver.Age(latest.Take.Since)), whose)
		}

		if latest.Waiting != nil {
			a.sayf("%s\n", waiting(name, *latest.Waiting, cooldown, resolver))
		}
	}

	return nil
}
