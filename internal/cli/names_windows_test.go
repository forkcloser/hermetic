//go:build windows

package cli_test

import (
	"path/filepath"
	"strings"
	"testing"
)

// On Windows a caller spells the extension too, in the case it likes, and a
// program of the environment finds a name on PATH whatever its case: typed,
// through its link, and called by a program that looks for it.
func TestANameWrittenWithACapitalIsCalledInAnyCase(t *testing.T) {
	t.Parallel()

	rigged := newRig(t)

	providing(t, rigged, "Greet")

	rigged.must("lock")

	hermetic := installed(t)
	links := filepath.Join(rigged.home, "bin")
	caller := rigged.environ("TOKEN=secret", "PATH="+links+basePath())
	asked := append([]string{asHermetic + "=1"}, caller...)

	if allowed := run(t, rigged.project, asked, hermetic, "allow"); allowed.status != 0 {
		t.Fatalf("allow: %+v", allowed)
	}

	for _, spelled := range []string{"Greet.exe", "greet.exe", "GREET.EXE"} {
		typed := filepath.Join(links, spelled)

		// The first call asks hermetic; the next is the launcher's own, which
		// with nothing to make this binary be hermetic would run the tests.
		for _, environ := range [][]string{asked, caller} {
			ran := run(t, rigged.project, environ, typed)
			if ran.status != 0 || !strings.HasPrefix(ran.stdout, "MODE=plain ") || ran.stderr != "" {
				t.Errorf("%s, typed: %+v; want the project's tool, sealed", spelled, ran)
			}
		}
	}

	for _, spelled := range []string{"Greet", "greet", "GREET"} {
		ran := rigged.child(rigged.environ(), "exec", "--", "cmd", "/c", spelled)
		if ran.status != 0 || !strings.HasPrefix(ran.stdout, "MODE=plain ") {
			t.Errorf("%s, called by a program of the environment: %+v", spelled, ran)
		}
	}
}
