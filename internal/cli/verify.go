package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"maps"
	"slices"

	"github.com/forkcloser/hermetic/internal/drawn"
	"github.com/forkcloser/hermetic/internal/manifest"
)

// ErrOptOuts is the error for a project that gives protections up, when asked
// that none be.
var ErrOptOuts = errors.New("protections are given up")

// verify resolves the project's packages again from their sources, and holds
// the result against the lock. It writes nothing.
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

	resolver := a.resolver(opened)

	for _, name := range named {
		if err := resolver.Again(ctx, from, lock, name); err != nil {
			return err
		}

		fmt.Fprintf(a.Stdout, "%s: what its source serves is what the lock records\n", name)
	}

	return nil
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

		for _, protection := range slices.Sorted(maps.Keys(entry.OptOut)) {
			given = append(given, fmt.Sprintf("%s gives up %s: %s", name, protection, entry.OptOut[protection]))
		}
	}

	if len(given) == 0 {
		return nil
	}

	return drawn.Rows(ErrOptOuts, given...)
}
