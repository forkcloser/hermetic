package main_test

import (
	"os/exec"
	"strings"
	"testing"
)

// The launcher runs for every typed name: whatever it links is paid for, and
// exposed, on each.
func TestTheLauncherLinksTheStandardLibraryAlone(t *testing.T) {
	t.Parallel()

	const module = "github.com/forkcloser/hermetic/"

	listed, err := exec.CommandContext(t.Context(), "go", "list", "-deps", ".").Output()
	if err != nil {
		t.Fatal(err)
	}

	ours := map[string]bool{
		module + "cmd/hermetic-launch": true,
		module + "internal/index":      true,
		module + "internal/locate":     true,
		module + "internal/run":        true,
		module + "internal/seal":       true,
	}

	for dependency := range strings.FieldsSeq(string(listed)) {
		first, _, _ := strings.Cut(dependency, "/")

		// A package of the standard library has no host in its path.
		if strings.Contains(first, ".") && !ours[dependency] {
			t.Errorf("the launcher links %s", dependency)
		}
	}
}
