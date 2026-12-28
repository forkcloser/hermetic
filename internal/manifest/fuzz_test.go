package manifest_test

import (
	"maps"
	"reflect"
	"slices"
	"testing"

	"github.com/forkcloser/hermetic/internal/manifest"
	"github.com/forkcloser/hermetic/internal/platform"
)

// Whatever a manifest's file holds, Parse answers. What it accepts is valid as
// a whole: everything hermetic then asks of it is answered, the same each time.
func FuzzParseAnswersForWhateverIsWritten(f *testing.F) {
	for _, seed := range manifests() {
		f.Add([]byte(seed))
	}

	f.Fuzz(func(t *testing.T, content []byte) {
		parsed, err := manifest.Parse(content)
		if err != nil {
			return
		}

		again, err := manifest.Parse(content)
		if err != nil || !reflect.DeepEqual(parsed, again) || parsed.Decisions() != again.Decisions() {
			t.Fatalf("one manifest is read as two: %v", err)
		}

		asked(parsed)
	})
}

// asked asks of a manifest all that hermetic asks of one.
func asked(parsed manifest.Manifest) {
	roots := manifest.Roots{Project: "/project", State: "/state", Shared: "/shared"}

	_ = parsed.Clash()
	_ = parsed.CheckHermetic("v1.0.0")
	_ = parsed.GivenUp()
	_ = parsed.Paths(roots.Project)
	_ = parsed.Versions()
	_ = parsed.Environment(roots, map[string]string{})
	_ = parsed.Places(roots)
	_ = parsed.Referred()

	for _, name := range parsed.Packages() {
		entry, _, _ := parsed.Package(name)

		_ = entry.Decision()
		_ = entry.GivenUp()
		_ = entry.Release()
		_, _ = entry.VersionOf(entry.Release())

		for _, target := range platform.All() {
			_ = entry.Asset(target)
			_ = entry.Emulates(target)

			// Where each kind of evidence is, for the kinds the entry names.
			for _, kind := range entry.Evidence() {
				switch kind {
				case manifest.EvidenceSigstore:
					_, _ = entry.Signed(target)
				case manifest.EvidenceMinisign:
					_, _ = entry.Minisigned(target)
				case manifest.EvidenceOpenPGP:
					_, _, _ = entry.OpenPGPSigned(target)
				case manifest.EvidenceCMS:
					_, _, _ = entry.CMSSigned(target)
				}
			}
		}

		_ = entry.For(parsed.Platforms)
	}
}

// A version comes from a publisher's list of its releases, and is written into
// the manifest by update. Whatever it is, the manifest written is the one that
// was there with that version in that entry and nothing else changed: a
// version that wrote a key of its own would be a publisher choosing the
// project's source or signer.
func FuzzSetVersionChangesTheVersionAlone(f *testing.F) {
	for _, seed := range manifests() {
		f.Add([]byte(seed), "v1.4.3")
	}

	f.Add([]byte(valid), "1\"\nsource = \"https://elsewhere.example/{version}")
	f.Add([]byte(valid), "1'''\n[tools.other]")
	f.Add([]byte(valid), "v1.4.3 # a comment")
	f.Add([]byte(valid), "")

	f.Fuzz(func(t *testing.T, content []byte, wanted string) {
		before, err := manifest.Parse(content)
		if err != nil {
			return
		}

		for _, name := range before.Packages() {
			written, err := manifest.SetVersion(content, name, wanted)
			if err != nil {
				continue
			}

			after, err := manifest.Parse(written)
			if err != nil {
				t.Fatalf("the version %q of %s makes a manifest that is refused: %v\n%s", wanted, name, err, written)
			}

			entry, _, _ := after.Package(name)
			if entry.Version != wanted {
				t.Fatalf("the version %q of %s is written as %q\n%s", wanted, name, entry.Version, written)
			}

			same(t, before, after, name, func(tool *manifest.Tool) { tool.Version = wanted })
		}
	})
}

// Remove takes one package away and leaves every other as it was.
func FuzzRemoveTakesOnePackageAway(f *testing.F) {
	for _, seed := range manifests() {
		f.Add([]byte(seed))
	}

	f.Fuzz(func(t *testing.T, content []byte) {
		before, err := manifest.Parse(content)
		if err != nil {
			return
		}

		for _, name := range before.Packages() {
			written, err := manifest.Remove(content, name)
			if err != nil {
				continue
			}

			after, err := manifest.Parse(written)
			if err != nil {
				// What is left may be no manifest: one whose include overrode the
				// package, or that names it elsewhere.
				continue
			}

			if _, _, found := after.Package(name); found {
				t.Fatalf("%s is removed and still there\n%s", name, written)
			}

			same(t, before, after, name, nil)
		}
	})
}

// same fails unless two manifests hold the same packages but for one, which
// the second holds as the first did once changed, or does not hold when there
// is no change to make.
func same(t *testing.T, before, after manifest.Manifest, name string, changed func(*manifest.Tool)) {
	t.Helper()

	want := map[string]manifest.Tool{}

	for _, each := range before.Packages() {
		entry, _, _ := before.Package(each)

		if each == name {
			if changed == nil {
				continue
			}

			changed(&entry)
		}

		want[each] = entry
	}

	got := map[string]manifest.Tool{}

	for _, each := range after.Packages() {
		got[each], _, _ = after.Package(each)
	}

	if !slices.Equal(slices.Sorted(maps.Keys(want)), slices.Sorted(maps.Keys(got))) {
		t.Fatalf("the packages were %v and are %v", slices.Sorted(maps.Keys(want)), slices.Sorted(maps.Keys(got)))
	}

	for each, entry := range want {
		if !reflect.DeepEqual(entry, got[each]) {
			t.Fatalf("%s was\n%+v\nand is\n%+v", each, entry, got[each])
		}
	}

	rest := func(of manifest.Manifest) manifest.Manifest {
		of.Tools, of.Artifacts = nil, nil

		return of
	}

	if !reflect.DeepEqual(rest(before), rest(after)) {
		t.Fatalf("what is no package was\n%+v\nand is\n%+v", rest(before), rest(after))
	}
}

// manifests is manifests that are valid, of every shape the tests write.
func manifests() []string {
	return []string{
		valid,
		"schema = 1\nplatforms = [\"linux/amd64\"]\n",
		valid + "\n[opt-out.tls-legacy]\n\"old.example.org:8443\" = \"it has nothing better\"\n",
		valid + `
[artifacts.corpus]
source = "https://example.org/corpus-{version}.tar.zst"
version = "2026.10"
extract = true
opt-out.authenticity = "not signed"
`,
	}
}

// A seed that is refused tells the fuzzer nothing of a manifest: each is one,
// and the last holds an artifact.
func TestEverySeedOfAManifestIsAManifest(t *testing.T) {
	t.Parallel()

	seeds := manifests()

	for at, seed := range seeds {
		if _, err := manifest.Parse([]byte(seed)); err != nil {
			t.Errorf("seed %d: %v\n%s", at, err, seed)
		}
	}

	last, err := manifest.Parse([]byte(seeds[len(seeds)-1]))
	if err != nil {
		t.Fatal(err)
	}

	if !slices.Contains(last.Packages(), "corpus") {
		t.Errorf("the last seed holds %v; want the artifact corpus", last.Packages())
	}
}
