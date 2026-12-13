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

	state, err := dirs.StateDir()
	if err != nil {
		return Locations{}, fmt.Errorf("the state directory: %w", err)
	}

	cache, err := dirs.CacheDir()
	if err != nil {
		return Locations{}, fmt.Errorf("the cache directory: %w", err)
	}

	return Locations{Config: config, Data: data, State: state, Cache: cache}, nil
}
