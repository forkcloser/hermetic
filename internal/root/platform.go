package root

import (
	"fmt"

	"github.com/forkcloser/go-filesystem/dirs"
)

// application names hermetic's directories under the platform's.
const application = "hermetic"

// Platform is where this process's operating system puts hermetic's files, read
// from the process's own environment. It names the directories, and creates
// none: whoever writes under one makes it.
func Platform() (Locations, error) {
	hermetic, err := dirs.For(application)
	if err != nil {
		return Locations{}, fmt.Errorf("hermetic's directories: %w", err)
	}

	config, err := hermetic.Config()
	if err != nil {
		return Locations{}, fmt.Errorf("the configuration directory: %w", err)
	}

	data, err := hermetic.Data()
	if err != nil {
		return Locations{}, fmt.Errorf("the data directory: %w", err)
	}

	state, err := hermetic.State()
	if err != nil {
		return Locations{}, fmt.Errorf("the state directory: %w", err)
	}

	cache, err := hermetic.Cache()
	if err != nil {
		return Locations{}, fmt.Errorf("the cache directory: %w", err)
	}

	return Locations{Config: config, Data: data, State: state, Cache: cache}, nil
}
