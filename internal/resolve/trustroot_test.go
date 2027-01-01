package resolve_test

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/forkcloser/hermetic/internal/fetch"
	"github.com/forkcloser/hermetic/internal/github"
	"github.com/forkcloser/hermetic/internal/lockfile"
	"github.com/forkcloser/hermetic/internal/manifest"
	"github.com/forkcloser/hermetic/internal/platform"
	"github.com/forkcloser/hermetic/internal/releasetest"
	"github.com/forkcloser/hermetic/internal/resolve"
	"github.com/forkcloser/hermetic/internal/store"
	"github.com/forkcloser/hermetic/internal/store/storetest"
	"github.com/forkcloser/hermetic/internal/verify"
	"github.com/forkcloser/hermetic/internal/verify/verifytest"
)

// unreachable is the network of a trust root's repository nobody can reach.
type unreachable struct{}

func (unreachable) RoundTrip(*http.Request) (*http.Response, error) {
	return nil, &net.OpError{Op: "dial", Net: "tcp", Err: syscall.ECONNREFUSED}
}

// A tool whose evidence is there, and whose trust root could not be read, is
// not a tool nothing authenticates: nothing was verified, and the failure is
// the request's. A trust root that is none is a verdict, as before.
func TestLockTellsATrustRootNotReadFromAToolNothingAuthenticates(t *testing.T) {
	t.Parallel()

	const release = "/curl/" + verifytest.Version + "/"

	lock := func(t *testing.T, trust verify.Trust) error {
		t.Helper()

		publisher := releasetest.Serve(t, map[string][]byte{
			release + verifytest.File:      verifytest.Read(t, verifytest.File),
			release + verifytest.Checksums: verifytest.Read(t, verifytest.Checksums),
			release + verifytest.Signature: verifytest.Read(t, verifytest.Signature),
		})

		base := t.TempDir()
		storetest.Writable(t, base)

		held, err := store.Open(store.Places{
			Trees: filepath.Join(base, "store"), Blobs: filepath.Join(base, "store"),
		}, store.Limits{})
		if err != nil {
			t.Fatal(err)
		}

		trust.Dir = filepath.Join(base, "trust")

		parsed, err := manifest.Parse([]byte(`
schema = 1
cooldown = { default = "0" }
platforms = ["linux/amd64"]

[tools.sbom]
source = "` + publisher.URL + release + verifytest.File + `"
version = "` + verifytest.Version + `"
unpack = "none"
provides = { sbom = "` + verifytest.File + `" }

[tools.sbom.authenticity.sigstore]
bundle = "` + publisher.URL + release + verifytest.Signature + `"
checksums = "` + publisher.URL + release + verifytest.Checksums + `"
source = { repository = "` + verifytest.Repository + `", id = ` + strconv.Itoa(verifytest.RepositoryID) +
			`, owner-id = ` + strconv.Itoa(verifytest.OwnerID) + `, ref = "refs/tags/{version}" }
signer = { workflow = "` + verifytest.Workflow + `" }
`))
		if err != nil {
			t.Fatal(err)
		}

		_, err = resolve.Resolver{
			Store: held, Fetch: newFetch(t, fetch.Options{Roots: publisher.Roots}), Report: func(string) {},
			Verify: &verify.Verifier{Trust: trust},
		}.Lock(t.Context(), parsed, lockfile.Lock{}, resolve.Allowed{})

		return err
	}

	if err := lock(t, verify.Trust{Root: verifytest.Read(t, verifytest.TrustRoot)}); err != nil {
		t.Fatalf("the tool under its trust root: %v", err)
	}

	unread := lock(t, verify.Trust{Client: &http.Client{Transport: unreachable{}}})

	switch {
	case unread == nil:
		t.Fatal("a tool locked under a trust root nobody read")
	case errors.Is(unread, resolve.ErrUnverified), errors.Is(unread, verify.ErrTrust),
		strings.Contains(unread.Error(), resolve.ErrUnverified.Error()):
		t.Errorf("%v: a verdict on a tool whose trust root was not read", unread)
	case !errors.Is(unread, fetch.ErrUnanswered):
		t.Errorf("%v: not a request that was not answered", unread)
	}

	refused := lock(t, verify.Trust{Root: []byte("not a trust root")})
	if !errors.Is(refused, resolve.ErrUnverified) || !errors.Is(refused, verify.ErrTrust) {
		t.Errorf("under a trust root that is none: %v; want a tool nothing authenticates, for want of a trust root",
			refused)
	}
}

// GitHub holds something for a file, and only its trust root tells its own word
// from a workflow's. With that root not read, `add` reads none of it: what it
// would say of the file is no verdict, and the failure is the request's.
func TestAddReadsNothingGitHubHoldsWhenItsTrustRootWasNotRead(t *testing.T) {
	t.Parallel()

	const (
		repository = "acme/greet"
		file       = "greet_1.0.0_linux_x86_64.tar.gz"
	)

	target, err := platform.Parse("linux/amd64")
	if err != nil {
		t.Fatal(err)
	}

	archive := releasetest.TarGz(t, releasetest.File{
		Name: "greet-1.0.0/bin/greet", Body: "#!/bin/sh\necho greet\n", Executable: true,
	})
	named := sha256.Sum256(archive)

	publisher := releasetest.Serve(t, map[string][]byte{
		"/" + repository + "/releases/download/v1.0.0/" + file: archive,
		"/repos/" + repository + "/attestations/sha256:" + hex.EncodeToString(named[:]): []byte(
			`{"attestations":[{"bundle":` + string(verifytest.Read(t, verifytest.Released)) + `}]}`,
		),
	})
	publisher.Describe(t, repository, 4242, 77)
	publisher.Publish(t, repository, releasetest.Release{
		Tag: "v1.0.0", Published: time.Now().Add(-48 * time.Hour), Files: []string{file},
	})

	describe := func(t *testing.T, trust verify.Trust) error {
		t.Helper()

		base := t.TempDir()
		storetest.Writable(t, base)

		held, err := store.Open(store.Places{
			Trees: filepath.Join(base, "store"), Blobs: filepath.Join(base, "store"),
		}, store.Limits{})
		if err != nil {
			t.Fatal(err)
		}

		trust.Root = verifytest.Read(t, verifytest.TrustRoot)
		trust.Dir = filepath.Join(base, "trust")
		client := newFetch(t, fetch.Options{Roots: publisher.Roots})

		_, err = resolve.Resolver{
			Store: held, Fetch: client, Report: func(string) {},
			GitHub: github.Client{Fetch: client, API: publisher.URL, Web: publisher.URL},
			Verify: &verify.Verifier{Trust: trust},
		}.Describe(t.Context(), resolve.Wanted{
			Repository: repository, Name: "greet", Version: "1.0.0", Platforms: []platform.Platform{target},
		})

		return err
	}

	// Under GitHub's trust root, what GitHub holds is read: it is not of this
	// file, and that is a verdict.
	read := describe(t, verify.Trust{GitHub: verifytest.Read(t, verifytest.GitHubTrustRoot)})
	if !errors.Is(read, verify.ErrEvidence) || fetch.Failed(read) {
		t.Fatalf("under GitHub's trust root: %v; want evidence that does not hold", read)
	}

	unread := describe(t, verify.Trust{Client: &http.Client{Transport: unreachable{}}})

	switch {
	case unread == nil:
		t.Fatal("a tool described with GitHub's trust root not read")
	case errors.Is(unread, verify.ErrEvidence), errors.Is(unread, verify.ErrTrust),
		errors.Is(unread, resolve.ErrUndecided):
		t.Errorf("%v: a verdict on what GitHub holds, its trust root not read", unread)
	case !errors.Is(unread, fetch.ErrUnanswered):
		t.Errorf("%v: not a request that was not answered", unread)
	}
}
