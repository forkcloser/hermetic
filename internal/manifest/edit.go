package manifest

import (
	"fmt"

	toml "github.com/forkcloser/go-toml"
)

// tableOf is the table of a manifest that holds a package's entry: the tools',
// unless the name is an artifact's.
func tableOf(content []byte, name string) string {
	if parsed, err := Parse(content); err == nil {
		if _, artifact, found := parsed.Package(name); found && artifact {
			return tableArtifacts
		}
	}

	return tableTools
}

// SetVersion returns a manifest with the version of a tool or of an artifact
// changed, and every other byte as it was.
func SetVersion(content []byte, tool, wanted string) ([]byte, error) {
	document, err := toml.Parse(content)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrInvalid, err)
	}

	if err := document.Set(toml.Key(tableOf(content, tool), tool, "version"), wanted); err != nil {
		return nil, fmt.Errorf("set the version of %s: %w", tool, err)
	}

	changed := document.Bytes()

	if _, err := Parse(changed); err != nil {
		return nil, err
	}

	return changed, nil
}

// SetSigner returns a manifest with the workflow that signs one kind of the
// evidence of a tool or of an artifact changed, and every other byte as it was.
func SetSigner(content []byte, tool, kind, workflow string) ([]byte, error) {
	document, err := toml.Parse(content)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrInvalid, err)
	}

	where := toml.Key(tableOf(content, tool), tool, "authenticity", kind, "signer", "workflow")
	if err := document.Set(where, workflow); err != nil {
		return nil, fmt.Errorf("set the signer of %s: %w", tool, err)
	}

	changed := document.Bytes()

	if _, err := Parse(changed); err != nil {
		return nil, err
	}

	return changed, nil
}
