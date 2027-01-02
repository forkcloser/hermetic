package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"time"

	"github.com/forkcloser/hermetic/internal/manifest"
	"github.com/forkcloser/hermetic/internal/prepare"
	"github.com/forkcloser/hermetic/internal/resolve"
	"github.com/forkcloser/hermetic/internal/root"
	"github.com/forkcloser/hermetic/internal/store"
)

// The window a pruning spares by default, and the longest it holds back from
// what was just committed.
const (
	unusedFor = "30d"
	settling  = time.Hour
)

type pruneReport struct {
	Schema int `json:"schema"`
	// Removed is whether anything was: false for a dry run.
	Removed bool  `json:"removed"`
	Trees   int   `json:"trees"`
	Blobs   int   `json:"blobs"`
	Bytes   int64 `json:"bytes"`
}

// storeCommand is the commands on the store itself, which need no project.
func (a App) storeCommand(ctx context.Context, arguments []string) error {
	if len(arguments) == 0 || arguments[0] != "prune" {
		return errUsage
	}

	window, dry, asJSON := unusedFor, false, false

	rest, err := a.flags("store prune", arguments[1:], func(set *flag.FlagSet) {
		jsonFlag(set, &asJSON)
		set.StringVar(&window, "unused-for", unusedFor, "spare what a project prepared within this period runs from")
		set.BoolVar(&dry, "dry-run", false, "say what would be removed, and remove nothing")
	})
	if err != nil || len(rest) != 0 {
		return errUsage
	}

	period, isPeriod := manifest.ParsePeriod(window)
	if !isPeriod {
		return fmt.Errorf("%w: --unused-for %q is not a period: 0, a count of days (30d) or of hours (12h)",
			root.ErrValue, window)
	}

	settings, err := root.Read(a.Environ, a.Platform)
	if err != nil {
		return err
	}

	held, err := store.Open(store.Places{
		Trees: settings.Root.Store(), Blobs: settings.Root.Downloads(),
	}, store.Limits{})
	if err != nil {
		return err
	}

	now := time.Now()

	// Held until the pruning is over: a project that is prepared meanwhile
	// records its use after it, and looks for its trees in what is left.
	used, done, err := prepare.Used(ctx, settings.Root, now.Add(-period))
	if err != nil {
		return err
	}

	defer done()

	// What was committed a moment ago may be a project's that has not finished
	// being prepared.
	// What stopped the pruning, and what the system would not let go of, is
	// said after what was removed.
	removed, left := held.Prune(ctx, used, now.Add(-min(period, settling)), dry)

	verb := "removed"
	if dry {
		verb = "would remove"
	}

	return errors.Join(a.write(
		asJSON,
		pruneReport{
			Schema:  reportSchema,
			Removed: !dry,
			Trees:   removed.Trees,
			Blobs:   removed.Blobs,
			Bytes:   removed.Bytes,
		},
		fmt.Sprintf("%s %d trees and %d downloads, %d bytes: what no project prepared within %s runs from",
			verb, removed.Trees, removed.Blobs, removed.Bytes, resolve.Period(period)),
	), left)
}
