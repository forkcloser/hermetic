package host_test

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/forkcloser/hermetic/internal/host"
)

func TestRead(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()

	absent, err := host.Read(os.ReadFile, filepath.Join(dir, host.File))
	if err != nil || len(absent.PassEnv) != 0 {
		t.Fatalf("a file that is not there: %+v, %v", absent, err)
	}

	path := filepath.Join(dir, host.File)
	if err = os.WriteFile(path, []byte("schema = 1\npass-env = [\"SSH_AUTH_SOCK\", \"AWS_*\"]\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	read, err := host.Read(os.ReadFile, path)
	if err != nil || !slices.Equal(read.PassEnv, []string{"SSH_AUTH_SOCK", "AWS_*"}) {
		t.Fatalf("got %+v, %v", read, err)
	}

	// A file that is there and cannot be read is not an empty configuration.
	if _, err := host.Read(os.ReadFile, dir); !errors.Is(err, host.ErrInvalid) {
		t.Fatalf("a directory: got %v, want an invalid configuration", err)
	}
}

func TestParseRefuses(t *testing.T) {
	t.Parallel()

	for title, content := range map[string]string{
		"not TOML":                  "schema = ",
		"no schema":                 `pass-env = ["HOME"]`,
		"another schema":            "schema = 2",
		"an unknown key":            "schema = 1\nmirrors = []",
		"a key in another case":     "Schema = 1",
		"a name that is not one":    "schema = 1\npass-env = [\"A B\"]",
		"a star that is not last":   "schema = 1\npass-env = [\"A*B\"]",
		"every variable":            "schema = 1\npass-env = [\"*\"]",
		"PATH":                      "schema = 1\npass-env = [\"PATH\"]",
		"one of hermetic's":         "schema = 1\npass-env = [\"HERMETIC_HOME\"]",
		"a pattern over hermetic's": "schema = 1\npass-env = [\"HERM*\"]",
		"every one of hermetic's":   "schema = 1\npass-env = [\"HERMETIC_*\"]",
		"a name twice":              "schema = 1\npass-env = [\"HOME\", \"HOME\"]",
		"a value of the wrong type": "schema = 1\npass-env = \"HOME\"",
	} {
		t.Run(title, func(t *testing.T) {
			t.Parallel()

			if _, err := host.Parse([]byte(content)); !errors.Is(err, host.ErrInvalid) {
				t.Fatalf("got %v, want an invalid configuration", err)
			}
		})
	}
}
