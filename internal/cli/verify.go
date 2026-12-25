package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"maps"
	"slices"

	"github.com/forkcloser/hermetic/internal/drawn"
	"github.com/forkcloser/hermetic/internal/lockfile"
	"github.com/forkcloser/hermetic/internal/manifest"
	"github.com/forkcloser/hermetic/internal/resolve"
)

// ErrOptOuts is the error for a project that gives protections up, when asked
// that none be.
var ErrOptOuts = errors.New("protections are given up")

// verify resolves the project's packages again from their sources, and holds
// the result against the lock. It writes nothing, and leaves the store as it
// found it.
func (a App) verify(ctx context.Context, arguments []string) error {
	noOptOuts := false

	named, err := a.flags("verify", arguments, func(set *flag.FlagSet) {
		set.BoolVar(&noOptOuts, "no-opt-outs", false, "fail when a package gives a protection up")
	})
	if err != nil {
		return errUsage
	}

	opened, err := a.open(false)
	if err != nil {
		return err
	}

	from := opened.project.Manifest

	if len(named) == 0 {
		named = packages(opened.project)
	}

	for _, name := range named {
		if !known(opened.project, name) {
			return fmt.Errorf("%w: the project has no tool or artifact named %s", ErrUnknown, name)
		}
	}

	lock, err := opened.project.Lock()
	if err != nil {
		return err
	}

	if noOptOuts {
		if err := optOuts(from, opened.project.Manifest.Hosts, named); err != nil {
			return err
		}
	}

	// One for the whole run: what it reads once of the trust roots is read once.
	resolver := a.resolver(opened)

	for _, name := range named {
		if err := again(ctx, resolver, opened, lock, name); err != nil {
			return err
		}

		fmt.Fprintf(a.Stdout, "%s: what its source serves is what the lock records\n", name)
	}

	return nil
}

// again resolves one package again into a scratch store, which is gone when
// it returns: what the check fetched, every platform's, is none of what the
// root holds, and what the root held is as it was.
func again(ctx context.Context, resolver resolve.Resolver, opened session, lock lockfile.Lock, name string) error {
	scratch, gone, err := opened.store.Scratch(ctx)
	if err != nil {
		return err
	}

	defer gone()

	// A copy of the run's resolver, with its verifier.
	resolver.Store = scratch

	return resolver.Again(ctx, opened.project.Manifest, lock, name)
}

// optOuts is nil when none of the packages named gives a protection up, and the
// project none with a host.
func optOuts(from manifest.Manifest, hosts map[string]manifest.Host, named []string) error {
	var given []string

	for _, host := range slices.Sorted(maps.Keys(hosts)) {
		given = append(
			given,
			fmt.Sprintf("with %s, the project gives up %s: %s", host, hosts[host].GivesUp, hosts[host].Why),
		)
	}

	for _, name := range named {
		entry, tool := from.Tools[name]
		if !tool {
			entry = from.Artifacts[name]
		}

		for _, each := range entry.GivenUp() {
			given = append(given, fmt.Sprintf("%s gives up %s: %s", name, each, each.Reason))
		}
	}

	if len(given) == 0 {
		return nil
	}

	return drawn.Rows(ErrOptOuts, given...)
}
