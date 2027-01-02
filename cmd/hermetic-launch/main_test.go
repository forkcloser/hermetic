package main_test

import (
	"os/exec"
	"strings"
	"testing"
)

// The launcher runs for every typed name: whatever it links is paid for, and
// exposed, on each. Beyond the standard library it may link two modules of file
// primitives, and what they link is held to the same list.
func TestTheLauncherLinksLittle(t *testing.T) {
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
		module + "internal/location":   true,
		module + "internal/root":       true,
		module + "internal/run":        true,
		module + "internal/seal":       true,
		module + "internal/textfile":   true,
	}

	allowed := func(dependency string) bool {
		for _, primitives := range []string{"go.farcloser.world/xos", "go.farcloser.world/filesystem"} {
			if dependency == primitives || strings.HasPrefix(dependency, primitives+"/") {
				return true
			}
		}

		return ours[dependency]
	}

	for dependency := range strings.FieldsSeq(string(listed)) {
		first, _, _ := strings.Cut(dependency, "/")

		// A package of the standard library has no host in its path.
		if strings.Contains(first, ".") && !allowed(dependency) {
			t.Errorf("the launcher links %s", dependency)
		}
	}
}
