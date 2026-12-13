package cli_test

import (
	"strconv"
	"strings"
	"testing"

	"github.com/forkcloser/hermetic/internal/cli"
	"github.com/forkcloser/hermetic/internal/verify/verifytest"
)

// released is an entry's word that GitHub states its file is of a release of a
// repository.
func released(repository string) string {
	return "\n[tools.sbom.authenticity.release]\nrepository = \"" + repository + "\"\nid = " +
		strconv.Itoa(
			verifytest.ReleasedRepositoryID,
		) + "\nowner-id = " + strconv.Itoa(verifytest.ReleasedOwnerID) + "\n"
}

func TestLockRefusesAFileGitHubDoesNotStateIsOfTheRelease(t *testing.T) {
	t.Parallel()

	rigged := signedRig(t)
	rigged.signed(released(verifytest.Repository))

	// What GitHub holds for the file is a workflow's attestation: no word of
	// GitHub's own.
	refused := rigged.hermetic(rigged.environ(), "lock")
	if refused.status != cli.ExitUnverified ||
		!strings.Contains(refused.stderr, "none states it is of the release "+verifytest.Version) {
		t.Fatalf("a workflow's attestation: exit %d\n%s", refused.status, refused.stderr)
	}

	// And GitHub's word for another release's files is none for this one.
	rigged.publisher.Set(attestationsPath(t),
		[]byte(`{"attestations":[{"bundle":`+string(verifytest.Read(t, verifytest.Released))+`}]}`))

	refused = rigged.hermetic(rigged.environ(), "lock")
	if refused.status != cli.ExitUnverified || !strings.Contains(refused.stderr, "the evidence does not hold") {
		t.Fatalf("the statement of another release: exit %d\n%s", refused.status, refused.stderr)
	}

	shown := rigged.must("show", "sbom")
	if want := "trusts\trelease " + verifytest.Version + " of " + verifytest.Repository +
		" (id 11847500, owner 5148717), stated by GitHub"; !strings.Contains(shown, want) {
		t.Errorf("show does not say %q:\n%s", want, shown)
	}
}

func TestAReleaseIsOfARepositoryPinnedByGitHubsNumbers(t *testing.T) {
	t.Parallel()

	rigged := signedRig(t)

	for title, entry := range map[string]string{
		"no numbers":       "\n[tools.sbom.authenticity.release]\nrepository = \"uutils/coreutils\"\n",
		"no repository":    "\n[tools.sbom.authenticity.release]\nid = 1\nowner-id = 2\n",
		"a ref":            released("uutils/coreutils") + "ref = \"refs/tags/{version}\"\n",
		"and given up":     released("uutils/coreutils") + "\n[tools.sbom.opt-out]\nauthenticity = \"unsigned\"\n",
		"not a repository": released("uutils"),
	} {
		rigged.signed(entry)

		if refused := rigged.hermetic(rigged.environ(), "lock"); refused.status != cli.ExitFailure {
			t.Errorf("%s: exit %d\n%s", title, refused.status, refused.stderr)
		}
	}
}
