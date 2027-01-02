package resolve_test

import (
	"net/http"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/forkcloser/hermetic/internal/digest"
	"github.com/forkcloser/hermetic/internal/fetch"
	"github.com/forkcloser/hermetic/internal/github"
	"github.com/forkcloser/hermetic/internal/manifest"
	"github.com/forkcloser/hermetic/internal/platform"
	"github.com/forkcloser/hermetic/internal/releasetest"
	"github.com/forkcloser/hermetic/internal/resolve"
	"github.com/forkcloser/hermetic/internal/store"
	"github.com/forkcloser/hermetic/internal/store/storetest"
	"github.com/forkcloser/hermetic/internal/verify"
	"github.com/forkcloser/hermetic/internal/verify/verifytest"
)

// held is what GitHub holds for a file: count attestations, a hundred a page,
// of which the release's own is at each place of own, GitHub's word of another
// release at each of word, and one that holds for nothing everywhere else.
type held struct {
	title     string
	count     int
	own, word []int
	// later is the status every page after the first is answered with, when
	// it is not 0.
	later int
}

// described is what add makes of a release whose file GitHub holds that for.
func described(t *testing.T, scene held) (resolve.Added, int, error) {
	t.Helper()

	const (
		name = "curl_8.23.0.5_linux_amd64"
		page = 100
	)

	file := verifytest.Read(t, verifytest.File)
	listing := "/repos/" + verifytest.Repository + "/attestations/" + digest.Of(file).String()

	publisher := releasetest.Serve(t, map[string][]byte{
		"/" + verifytest.Repository + "/releases/download/" + verifytest.Version + "/" + name: file,
	})
	publisher.Describe(t, verifytest.Repository, verifytest.RepositoryID, verifytest.OwnerID)
	publisher.Publish(t, verifytest.Repository, releasetest.Release{
		Tag: verifytest.Version, Published: time.Now().Add(-48 * time.Hour), Files: []string{name},
	})

	own := `{"bundle":` + string(verifytest.Read(t, verifytest.Attestation)) + `}`
	word := `{"bundle":` + string(verifytest.Read(t, verifytest.Released)) + `}`

	publisher.Handle(listing, func(writer http.ResponseWriter, request *http.Request) {
		from, _ := strconv.Atoi(request.URL.Query().Get("after"))

		if from > 0 && scene.later != 0 {
			writer.WriteHeader(scene.later)

			return
		}

		listed := make([]string, 0, page)

		for number := from; number < min(from+page, scene.count); number++ {
			switch {
			case slices.Contains(scene.own, number):
				listed = append(listed, own)
			case slices.Contains(scene.word, number):
				listed = append(listed, word)
			default:
				listed = append(listed, `{"bundle":{"number":`+strconv.Itoa(number)+`}}`)
			}
		}

		if from+page < scene.count {
			writer.Header().Set("Link", `<`+publisher.URL+listing+`?per_page=100&after=`+
				strconv.Itoa(from+page)+`>; rel="next"`)
		}

		_, _ = writer.Write([]byte(`{"attestations":[` + strings.Join(listed, ",") + `]}`))
	})

	base := t.TempDir()
	storetest.Writable(t, base)

	files, err := store.Open(store.Places{
		Trees: filepath.Join(base, "store"), Blobs: filepath.Join(base, "store"),
	}, store.Limits{})
	if err != nil {
		t.Fatal(err)
	}

	target, err := platform.Parse("linux/amd64")
	if err != nil {
		t.Fatal(err)
	}

	client := newFetch(t, fetch.Options{Roots: publisher.Roots})

	added, err := resolve.Resolver{
		Store: files, Fetch: client, Report: func(string) {},
		GitHub: github.Client{Fetch: client, API: publisher.URL, Web: publisher.URL},
		Verify: &verify.Verifier{Trust: verify.Trust{
			Root:   verifytest.Read(t, verifytest.TrustRoot),
			GitHub: verifytest.Read(t, verifytest.GitHubTrustRoot),
			Dir:    filepath.Join(base, "trust"),
		}},
	}.Describe(t.Context(), resolve.Wanted{
		Repository: verifytest.Repository, Name: "curl", Version: strings.TrimPrefix(verifytest.Version, "v"),
		Platforms: []platform.Platform{target}, Signer: verifytest.Workflow,
	})

	return added, publisher.Requests(listing), err
}

// add writes in the entry the attestation a release's workflow made for the
// file, wherever it stands among what GitHub holds for that file: after others
// that hold for nothing, beside GitHub's word of another release, and past the
// first page. The list is read to its end wherever it stands.
func TestAddTakesTheReleasesAttestationAmongAllGitHubHolds(t *testing.T) {
	t.Parallel()

	for _, scene := range []held{
		{title: "alone", count: 1, own: []int{0}},
		{title: "after one that holds for nothing", count: 2, own: []int{1}},
		{title: "before one that holds for nothing", count: 2, own: []int{0}},
		{title: "twice", count: 2, own: []int{0, 1}},
		{title: "after GitHub's word of another release", count: 2, own: []int{1}, word: []int{0}},
		{title: "before GitHub's word of another release", count: 2, own: []int{0}, word: []int{1}},
		{title: "last of 99", count: 99, own: []int{98}},
		{title: "last of the first page of 250", count: 250, own: []int{99}},
		{title: "first of the second page of 250", count: 250, own: []int{100}},
		{title: "last of 250", count: 250, own: []int{249}},
	} {
		t.Run(scene.title, func(t *testing.T) {
			t.Parallel()

			added, asked, err := described(t, scene)
			if err != nil {
				t.Fatalf("Describe = %v", err)
			}

			who := added.Tool.Authenticity.Attestation
			if who == nil || who.Signer.Workflow != verifytest.Workflow ||
				who.Source.Repository != verifytest.Repository ||
				who.Source.ID != verifytest.RepositoryID ||
				who.Source.OwnerID != verifytest.OwnerID {
				t.Errorf(
					"the entry's attestation = %+v; want %s, of %s",
					who,
					verifytest.Workflow,
					verifytest.Repository,
				)
			}

			if signer := added.Signers[manifest.EvidenceAttestation]; signer != verifytest.Workflow {
				t.Errorf("the attestation's signer = %q; want %s", signer, verifytest.Workflow)
			}

			// GitHub's word of another release says nothing of this one.
			if added.Tool.Authenticity.Release != nil {
				t.Errorf("the entry's release = %+v; want none", added.Tool.Authenticity.Release)
			}

			// Read to its end to write the entry, and again to hold the file
			// to the entry before it is unpacked, as locking does.
			if pages := (scene.count + 99) / 100; asked != 2*pages {
				t.Errorf("the list was asked for %d times; want its %d pages twice", asked, pages)
			}
		})
	}
}

// What GitHub holds and none of which holds for the release is a refusal, not
// a tool with no evidence: and so is a list that cannot be read to its end,
// whatever its first page held.
func TestAddRefusesWhenNoAttestationGitHubHoldsIsTheReleases(t *testing.T) {
	t.Parallel()

	for _, scene := range []held{
		{title: "none of 3", count: 3},
		{title: "GitHub's word of another release alone", count: 1, word: []int{0}},
		{title: "none of 250", count: 250},
		{title: "first of 250, the second page gone", count: 250, own: []int{0}, later: http.StatusNotFound},
		{title: "none of 250, the second page gone", count: 250, later: http.StatusNotFound},
		{title: "first of 250, the second page failing", count: 250, own: []int{0}, later: http.StatusInternalServerError},
	} {
		t.Run(scene.title, func(t *testing.T) {
			t.Parallel()

			added, _, err := described(t, scene)
			if err == nil {
				t.Fatalf("Describe = %+v; want it refused", added.Tool.Authenticity)
			}

			if read := scene.later == 0; read != strings.Contains(err.Error(), "none is accepted") {
				t.Errorf(
					"Describe = %v; want \"none is accepted\" of a list read to its end, and of that one alone",
					err,
				)
			}
		})
	}
}
