package cli_test

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/forkcloser/hermetic/internal/cli"
	"github.com/forkcloser/hermetic/internal/lockfile"
	"github.com/forkcloser/hermetic/internal/manifest"
	"github.com/forkcloser/hermetic/internal/verify/verifytest"
)

func TestAddDoesNotReadGitHubsWordWithoutItsTrustRoot(t *testing.T) {
	t.Parallel()

	// The files of the release, by their digests: the same in every rig.
	first, _ := unaddedRig(t)
	first.must("add", "--opt-out", "authenticity=a test's tool, signed by nobody", greetRepository)

	lock, err := lockfile.Parse([]byte(first.read(filepath.Join(first.project, manifest.Directory, lockfile.File))))
	if err != nil {
		t.Fatal(err)
	}

	// GitHub holds something for each: its own word for the release, or a
	// workflow's. Which, only its trust root tells.
	rigged, written := unaddedRig(t)

	for _, each := range lock.Tools["greet"].Assets {
		rigged.publisher.Set("/repos/"+greetRepository+"/attestations/"+each.Digest.String(),
			[]byte(`{"attestations":[{"bundle":`+string(verifytest.Read(t, verifytest.Released))+`}]}`))
	}

	var stderr bytes.Buffer

	status := here(t.Context(), cli.App{
		Args: []string{"add", greetRepository}, Environ: rigged.environ(), Dir: rigged.project,
		Executable: os.Args[0], Stdout: io.Discard, Stderr: &stderr, Roots: rigged.publisher.Roots,
		GitHub: rigged.publisher.URL, GitHubWeb: rigged.publisher.URL, Now: rigged.now,
		TrustRoot: verifytest.Read(t, verifytest.TrustRoot),
		// One that cannot be had.
		GitHubTrustRoot: []byte("{}"),
	})

	said := stderr.String()

	if status != cli.ExitUnverified || !strings.Contains(said, "no trust root: GitHub's") {
		t.Errorf("add exited %d, saying:\n%s\nwant exit %d, for GitHub's trust root", status, said, cli.ExitUnverified)
	}

	// What could not be read is not what the publisher does not offer.
	for _, verdict := range []string{"offers no evidence", "--opt-out"} {
		if strings.Contains(said, verdict) {
			t.Errorf("add says %q of evidence it could not read:\n%s", verdict, said)
		}
	}

	if now := rigged.manifestText(); now != written {
		t.Errorf("add wrote the manifest:\n%s", now)
	}
}
