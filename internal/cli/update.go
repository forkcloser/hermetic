package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/forkcloser/hermetic/internal/manifest"
	"github.com/forkcloser/hermetic/internal/resolve"
)

// wanted is one tool an update is asked for, and the version when one is named.
type wanted struct {
	name, version string
}

// targets reads what an update names, "<tool>" or "<tool>@<version>"; every
// tool of the manifest when it names none.
func targets(named []string, from manifest.Manifest) ([]wanted, error) {
	if len(named) == 0 {
		all := make([]wanted, 0, len(from.Tools))
		for _, name := range slices.Sorted(maps.Keys(from.Tools)) {
			all = append(all, wanted{name: name})
		}

		return all, nil
	}

	asked := make([]wanted, 0, len(named))

	for _, each := range named {
		name, version, _ := strings.Cut(each, "@")

		if _, found := from.Tools[name]; !found {
			return nil, fmt.Errorf("%w: the project has no tool named %s", ErrUnknown, name)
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
	changes              []string
}

func (a App) update(ctx context.Context, arguments []string) error {
	offline, downgrade, noCooldown := false, false, false

	named, err := flags("update", arguments, func(set *flag.FlagSet) {
		offlineFlag(set, &offline)
		set.BoolVar(&downgrade, "allow-downgrade", false, "take a version older than the one locked")
		set.BoolVar(&noCooldown, "no-cooldown", false, "take the latest version, however recent")
	})
	if err != nil {
		return errUsage
	}

	opened, err := a.open(offline)
	if err != nil {
		return err
	}

	done, err := writing(opened.settings.Root.Writing(opened.project.Repository, opened.project.Dir))
	if err != nil {
		return err
	}

	defer done()

	return a.updateLocked(ctx, opened, named, downgrade, noCooldown)
}

// updateLocked is update once it is the one writer of the project's lock.
func (a App) updateLocked(ctx context.Context, opened session, named []string, downgrade, noCooldown bool) error {
	// Read under the lock: the manifest another update just rewrote, not the one
	// found before waiting for it.
	content, err := os.ReadFile(opened.project.ManifestPath())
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
		allowed:    resolve.Allowed{Young: map[string]bool{}, Downgrade: map[string]bool{}},
		noCooldown: noCooldown, explicit: len(named) > 0,
	}

	for _, each := range asked {
		run.allowed.Downgrade[each.name] = downgrade

		if err = run.tool(ctx, each); err != nil {
			return err
		}
	}

	updated, err := manifest.Parse(run.content)
	if err != nil {
		return fmt.Errorf("%s: %w", opened.project.ManifestPath(), err)
	}

	lock, err := run.resolver.Lock(ctx, updated, previousLock(opened.project), run.allowed)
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
		fmt.Fprintln(a.Stdout, change)
	}

	return nil
}

// tool decides the version one tool is updated to, and writes it in the
// manifest's bytes.
func (u *updating) tool(ctx context.Context, asked wanted) error {
	entry := u.from.Tools[asked.name]
	cooldown := u.from.CooldownOf(u.resolver.Origin(entry))
	target := asked.version

	if target == "" {
		effective := cooldown
		if u.noCooldown {
			effective = 0
		}

		latest, err := u.resolver.Latest(ctx, asked.name, entry, effective)

		// Among every tool, one whose versions are not listed is said and left
		// as it is; named, it is the failure of what was asked.
		if errors.Is(err, resolve.ErrUnlisted) && !u.explicit {
			u.app.report(fmt.Sprintf("%s %s: %v", asked.name, entry.Version, err))

			return nil
		}

		if err != nil {
			return err
		}

		if latest.Waiting != nil {
			u.app.report(waiting(asked.name, *latest.Waiting, cooldown, u.resolver))
		}

		if latest.Take == nil {
			u.app.report(fmt.Sprintf("%s %s is the latest", asked.name, entry.Version))

			return nil
		}

		target = latest.Take.Version
	}

	changed, err := manifest.SetVersion(u.content, asked.name, target)
	if err != nil {
		return err
	}

	// The cooldown was applied here, or given up by naming the version or by
	// the flag: locking does not ask again.
	u.allowed.Young[asked.name] = true

	if target == entry.Version {
		return u.young(ctx, asked.name, entry, cooldown)
	}

	rewritten, err := manifest.Parse(changed)
	if err != nil {
		return fmt.Errorf("%s: %w", asked.name, err)
	}

	u.content = changed
	u.changes = append(u.changes, fmt.Sprintf("%s %s → %s", asked.name, entry.Version, target))

	return u.young(ctx, asked.name, rewritten.Tools[asked.name], cooldown)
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

	rest, err := flags("outdated", arguments, func(set *flag.FlagSet) { offlineFlag(set, &offline) })
	if err != nil || len(rest) != 0 {
		return errUsage
	}

	opened, err := a.open(offline)
	if err != nil {
		return err
	}

	resolver, from := a.resolver(opened), opened.project.Manifest

	for _, name := range slices.Sorted(maps.Keys(from.Tools)) {
		entry := from.Tools[name]
		cooldown := from.CooldownOf(resolver.Origin(entry))

		latest, err := resolver.Latest(ctx, name, entry, cooldown)
		if errors.Is(err, resolve.ErrUnlisted) {
			fmt.Fprintf(a.Stdout, "%s %s: %v\n", name, entry.Version, err)

			continue
		}

		if err != nil {
			return err
		}

		if latest.Take == nil {
			fmt.Fprintf(a.Stdout, "%s %s is the latest\n", name, entry.Version)
		} else {
			fmt.Fprintf(a.Stdout, "%s %s → %s, published %s ago\n",
				name, entry.Version, latest.Take.Version, resolve.Period(resolver.Age(latest.Take.Since)))
		}

		if latest.Waiting != nil {
			fmt.Fprintln(a.Stdout, waiting(name, *latest.Waiting, cooldown, resolver))
		}
	}

	return nil
}
