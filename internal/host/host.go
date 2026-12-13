// Package host reads the host configuration: the one file in which the principal
// says what holds for every project on this machine.
//
//	schema = 1
//	pass-env = ["SSH_AUTH_SOCK", "AWS_*"]
//
// Reading is strict, and a file that cannot be read as it is written is an
// error, never an empty configuration: what it says may be what keeps a secret
// out of a command.
package host

import (
	"errors"
	"fmt"
	"io/fs"
	"regexp"
	"slices"
	"strings"

	toml "github.com/forkcloser/go-toml"
	xos "github.com/forkcloser/go-xos"
)

const (
	// File is the configuration's name, in the root's configuration directory.
	File = "config.toml"
	// Schema is the format this package reads.
	Schema = 1
)

// ErrInvalid is the error for a host configuration that cannot be used as it is
// written.
var ErrInvalid = errors.New("invalid host configuration")

// Configuration is what the principal says for every project.
type Configuration struct {
	// PassEnv names the caller's variables every sealed command gets, whatever
	// its project asks for. A name ending in "*" stands for every name that
	// starts with what precedes it.
	PassEnv []string
}

type file struct {
	Schema  int      `toml:"schema"`
	PassEnv []string `toml:"pass-env"`
}

// hermetics starts the name of every variable that is hermetic's.
const hermetics = "HERMETIC_"

// overHermetics reports whether a pattern stands for names that are hermetic's.
func overHermetics(pattern string) bool {
	stem, wild := strings.CutSuffix(pattern, "*")

	return wild && strings.HasPrefix(hermetics, stem)
}

var passName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*\*?$`)

// Read reads the configuration at path. A file that is not there is an empty
// configuration.
func Read(path string) (Configuration, error) {
	content, err := xos.ReadFile(path) // #nosec G304 -- the root's own file, at the path the root gives.
	if errors.Is(err, fs.ErrNotExist) {
		return Configuration{}, nil
	}

	if err != nil {
		return Configuration{}, fmt.Errorf("%w: %w", ErrInvalid, err)
	}

	read, err := Parse(content)
	if err != nil {
		return Configuration{}, fmt.Errorf("%s: %w", path, err)
	}

	return read, nil
}

// Parse reads a configuration.
func Parse(content []byte) (Configuration, error) {
	var read file

	if err := toml.Decode(content, &read); err != nil {
		return Configuration{}, fmt.Errorf("%w: %w", ErrInvalid, err)
	}

	if read.Schema != Schema {
		return Configuration{}, fmt.Errorf(
			"%w: schema = %d is required, and it says %d",
			ErrInvalid,
			Schema,
			read.Schema,
		)
	}

	for index, name := range read.PassEnv {
		switch {
		case !passName.MatchString(name):
			return Configuration{}, fmt.Errorf("%w: pass-env: %q is not a variable's name", ErrInvalid, name)
		case name == "PATH" || strings.HasPrefix(name, hermetics) || overHermetics(name):
			return Configuration{}, fmt.Errorf("%w: pass-env: %s names what is hermetic's to set", ErrInvalid, name)
		case slices.Contains(read.PassEnv[:index], name):
			return Configuration{}, fmt.Errorf("%w: pass-env names %s twice", ErrInvalid, name)
		}
	}

	return Configuration{PassEnv: read.PassEnv}, nil
}
