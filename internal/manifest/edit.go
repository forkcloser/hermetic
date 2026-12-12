package manifest

import (
	"fmt"

	toml "github.com/forkcloser/go-toml"
)

// SetVersion returns a manifest with a tool's version changed, and every other
// byte as it was.
func SetVersion(content []byte, tool, wanted string) ([]byte, error) {
	document, err := toml.Parse(content)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrInvalid, err)
	}

	if err := document.Set(toml.Key("tools", tool, "version"), wanted); err != nil {
		return nil, fmt.Errorf("set the version of %s: %w", tool, err)
	}

	changed := document.Bytes()

	if _, err := Parse(changed); err != nil {
		return nil, err
	}

	return changed, nil
}
