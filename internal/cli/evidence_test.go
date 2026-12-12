package cli_test

import (
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/forkcloser/hermetic/internal/cli"
	"github.com/forkcloser/hermetic/internal/digest"
	"github.com/forkcloser/hermetic/internal/manifest"
	"github.com/forkcloser/hermetic/internal/platform"
	"github.com/forkcloser/hermetic/internal/releasetest"
	"github.com/forkcloser/hermetic/internal/store/storetest"
	"github.com/forkcloser/hermetic/internal/verify/verifytest"
)

// The paths a publisher and GitHub serve the signed release at.
const (
	releasePath   = "/curl/" + verifytest.Version + "/"
	filePath      = releasePath + verifytest.File
	checksumsPath = releasePath + verifytest.Checksums
	signaturePath = releasePath + verifytest.Signature
)

func attestationsPath(t *testing.T) string {
	t.Helper()

	return "/repos/" + verifytest.Repository + "/attestations/" +
		digest.Of(verifytest.Read(t, verifytest.File)).String()
}

// signedRig is a project whose one tool is the signed release's file, a server
// that is its publisher and GitHub at once, and a root.
func signedRig(t *testing.T) rig {
	t.Helper()

	publisher := releasetest.Serve(t, map[string][]byte{
		filePath:      verifytest.Read(t, verifytest.File),
		checksumsPath: verifytest.Read(t, verifytest.Checksums),
		signaturePath: verifytest.Read(t, verifytest.Signature),
		attestationsPath(t): []byte(
			`{"attestations":[{"bundle":` + string(verifytest.Read(t, verifytest.Attestation)) + `}]}`,
		),
	})

	projectDir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}

	home := t.TempDir()
	storetest.Writable(t, home)

	return rig{t: t, publisher: publisher, project: projectDir, home: home, asset: filePath}
}

// identity is the release's own, as a manifest writes it.
func identity() string {
	return `source = { repository = "` + verifytest.Repository + `", id = ` + strconv.Itoa(verifytest.RepositoryID) +
		`, owner-id = ` + strconv.Itoa(verifytest.OwnerID) + `, ref = "refs/tags/{version}" }
signer = { workflow = "` + verifytest.Workflow + `" }
`
}

// signed writes the project's manifest, with what it says of the tool's
// authenticity.
func (r rig) signed(authenticity string) {
	r.t.Helper()

	host, err := platform.Host()
	if err != nil {
		r.t.Fatal(err)
	}

	content := `schema = 1
cooldown = { default = "0" }
platforms = ["` + host.String() + `"]

[tools.sbom]
source = "` + r.publisher.URL + `/curl/{version}/` + verifytest.File + `"
version = "` + verifytest.Version + `"
unpack = "none"
provides = { sbom = "` + verifytest.File + `" }
` + authenticity

	if err := errors.Join(
		os.MkdirAll(filepath.Join(r.project, manifest.Directory), 0o755),
		os.WriteFile(filepath.Join(r.project, manifest.Directory, manifest.File), []byte(content), 0o644),
	); err != nil {
		r.t.Fatal(err)
	}
}

func attested(rig) string {
	return "\n[tools.sbom.authenticity.attestation]\n" + identity()
}

func sigstore(r rig) string {
	return "\n[tools.sbom.authenticity.sigstore]\nbundle = \"" + r.publisher.URL + signaturePath +
		"\"\nchecksums = \"" + r.publisher.URL + checksumsPath + "\"\n" + identity()
}

func TestLockVerifiesTheEvidenceNamed(t *testing.T) {
	t.Parallel()

	rigged := signedRig(t)
	rigged.signed(attested(rigged) + sigstore(rigged))

	// What a manifest names vouches for nothing until it is verified.
	unverified := "sbom\t" + verifytest.Version + "\tgives up nothing\tvouched for by nothing verified yet\tnot locked\n"
	if got := rigged.must("list"); got != unverified {
		t.Errorf("list before lock: %q; want %q", got, unverified)
	}

	rigged.must("lock")

	lock, err := os.ReadFile(filepath.Join(rigged.project, manifest.Directory, "hermetic.lock"))
	if err != nil {
		t.Fatal(err)
	}

	if !strings.Contains(string(lock), "evidence = [\"attestation\", \"sigstore\"]\nprovenance = true\n") {
		t.Errorf("the lock does not record what was verified:\n%s", lock)
	}

	want := "sbom\t" + verifytest.Version + "\tgives up nothing\tvouched for by attestation, sigstore, with provenance\n"
	if got := rigged.must("list"); got != want {
		t.Errorf("list: %q; want %q", got, want)
	}

	shown := rigged.must("show", "sbom")
	for _, line := range []string{
		"trusts\tattestation by " + verifytest.Workflow + ", building " + verifytest.Repository +
			" (id 1368697612, owner 361740014) at " + verifytest.Tag + ", on hosted runners",
		"trusts\tsigstore by " + verifytest.Workflow,
	} {
		if !strings.Contains(shown, line) {
			t.Errorf("show does not say %q:\n%s", line, shown)
		}
	}

	// A signature alone states nothing of how the file was built.
	rigged.signed(sigstore(rigged))
	rigged.must("lock")

	want = "sbom\t" + verifytest.Version + "\tgives up nothing\tvouched for by sigstore\n"
	if got := rigged.must("list"); got != want {
		t.Errorf("list: %q; want %q", got, want)
	}

	rigged.must("install")
}

func TestLockRefusesEvidenceThatDoesNotHold(t *testing.T) {
	t.Parallel()

	another := strings.Replace(identity(), strconv.Itoa(verifytest.RepositoryID), "42", 1)

	for name, test := range map[string]struct {
		authenticity func(rig) string
		serve        func(*testing.T, *releasetest.Server)
		says         string
		status       int
	}{
		"no evidence named, and none given up": {
			authenticity: func(rig) string { return "" },
			says:         "names no evidence",
			status:       cli.ExitUnverified,
		},
		"an attestation from another repository id": {
			authenticity: func(rig) string { return "\n[tools.sbom.authenticity.attestation]\n" + another },
			says:         `the source repository's id is "1368697612", and "42" is named`,
			status:       cli.ExitUnverified,
		},
		"no attestation at GitHub": {
			authenticity: attested,
			serve: func(t *testing.T, publisher *releasetest.Server) {
				t.Helper()
				publisher.Set(attestationsPath(t), nil)
			},
			says:   "no attestation",
			status: cli.ExitUnverified,
		},
		"an attestation of another file": {
			authenticity: attested,
			serve: func(t *testing.T, publisher *releasetest.Server) {
				t.Helper()
				publisher.Set(filePath, []byte("not what was released"))
				publisher.Set("/repos/"+verifytest.Repository+"/attestations/"+
					digest.Of([]byte("not what was released")).String(),
					[]byte(`{"attestations":[{"bundle":`+string(verifytest.Read(t, verifytest.Attestation))+`}]}`))
			},
			says:   "the evidence does not hold",
			status: cli.ExitUnverified,
		},
		"checksums that list another digest": {
			authenticity: sigstore,
			serve: func(t *testing.T, publisher *releasetest.Server) {
				t.Helper()
				publisher.Set(filePath, []byte("not what was released"))
			},
			says:   "it lists " + verifytest.File,
			status: cli.ExitUnverified,
		},
		"checksums that are not the ones signed": {
			authenticity: sigstore,
			serve: func(t *testing.T, publisher *releasetest.Server) {
				t.Helper()

				content := []byte("not what was released")
				publisher.Set(filePath, content)
				publisher.Set(checksumsPath, []byte(digest.Of(content).Hex()+"  "+verifytest.File+"\n"))
			},
			says:   "the evidence does not hold",
			status: cli.ExitUnverified,
		},
		"a bundle the publisher does not serve": {
			authenticity: sigstore,
			serve: func(_ *testing.T, publisher *releasetest.Server) {
				publisher.Set(signaturePath, nil)
			},
			says:   "404",
			status: cli.ExitNetwork,
		},
		"evidence named, and given up": {
			authenticity: func(r rig) string { return "opt-out.authenticity = \"why not\"\n" + attested(r) },
			says:         "one or the other",
			status:       cli.ExitFailure,
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			rigged := signedRig(t)
			rigged.signed(test.authenticity(rigged))

			if test.serve != nil {
				test.serve(t, rigged.publisher)
			}

			ran := rigged.hermetic(rigged.environ(), "lock")
			if ran.status != test.status || !strings.Contains(ran.stderr, test.says) {
				t.Fatalf("lock exited %d, saying:\n%s\nwant exit %d and a refusal that says %q",
					ran.status, ran.stderr, test.status, test.says)
			}

			if _, err := os.Stat(filepath.Join(rigged.project, manifest.Directory, "hermetic.lock")); err == nil {
				t.Error("a lock was written")
			}
		})
	}
}

func TestHermeticsOwnTokenIsPresentedToGitHub(t *testing.T) {
	t.Parallel()

	rigged := signedRig(t)
	rigged.signed(attested(rigged))

	ran := rigged.hermetic(rigged.environ("HERMETIC_GITHUB_TOKEN=a-secret"), "lock")
	if ran.status != 0 {
		t.Fatal(ran.stderr)
	}

	if got := rigged.publisher.Authorization(attestationsPath(t)); got != "Bearer a-secret" {
		t.Errorf("GitHub was asked with %q", got)
	}
}
