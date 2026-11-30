package root

import (
	"fmt"
	"sync"

	"github.com/mycophonic/primordium/filesystem/dirs"
)

// application names hermetic's directories under the platform's.
const application = "hermetic"

var named sync.Once //nolint:gochecknoglobals // dirs takes its name once per process.

// Platform is where this process's operating system puts hermetic's files, read
// from the process's own environment. It creates the directories it names.
func Platform() (Locations, error) {
	named.Do(func() { dirs.SetAppName(application) })

	config, err := dirs.ConfigDir()
	if err != nil {
		return Locations{}, fmt.Errorf("the configuration directory: %w", err)
	}

	data, err := dirs.DataDir()
	if err != nil {
		return Locations{}, fmt.Errorf("the data directory: %w", err)
	}

	// dirs names no state directory: where the platform has one of its own
	// (XDG_STATE_HOME), hermetic's state is with its data until dirs does.
	return Locations{Config: config, Data: data, State: data}, nil
}
