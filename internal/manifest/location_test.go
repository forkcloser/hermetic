package manifest_test

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/forkcloser/hermetic/internal/manifest"
)

const located = `
[locations]
tmp = "{project}/.build/tmp"
cache = "{state}/cache"
modules = "{shared}/go/mod"
`

// A location is a directory under the project, under what the root keeps for
// its repository, or under what it keeps for every project; a variable refers
// to it by name.
func TestLocationsAreUnderTheProjectOrTheRoot(t *testing.T) {
	t.Parallel()

	written := strings.Replace(valid, `MODE = "plain"`, `MODE = "plain", GOMODCACHE = "{location:modules}/x"`, 1)
	parsed := parse(t, written+located)

	roots := manifest.Roots{Project: "/work/project", State: "/root/state", Shared: "/root/shared"}

	want := map[string]string{
		"tmp":     filepath.FromSlash("/work/project/.build/tmp"),
		"cache":   filepath.FromSlash("/root/state/cache"),
		"modules": filepath.FromSlash("/root/shared/go/mod"),
	}

	places := parsed.Places(roots)
	for name, where := range want {
		if places[name].Dir() != where {
			t.Errorf("the location %s is %q, want %q", name, places[name].Dir(), where)
		}
	}

	if len(places) != len(want) {
		t.Errorf("Places = %v", places)
	}

	set := parsed.Environment(roots, nil)
	if got, expected := set["GOMODCACHE"], want["modules"]+"/x"; got != expected {
		t.Errorf("GOMODCACHE = %q, want %q", got, expected)
	}

	if set["TMPDIR"] != "/work/project/.build/tmp" {
		t.Errorf("TMPDIR = %q", set["TMPDIR"])
	}

	if parse(t, valid+located).Decisions() == parse(t, valid).Decisions() ||
		parsed.Decisions() == parse(
			t,
			written+strings.Replace(located, "{state}/cache", "{shared}/cache", 1),
		).Decisions() {
		t.Error("where the tools write is not among the manifest's decisions")
	}
}

func TestLocationsRefuse(t *testing.T) {
	t.Parallel()

	for title, written := range map[string]string{
		"a directory of the host":         valid + "\n[locations]\ntmp = \"/tmp/build\"\n",
		"a directory of the home":         valid + "\n[locations]\ncache = \"{home}/.cache/x\"\n",
		"a root itself":                   valid + "\n[locations]\ncache = \"{state}\"\n",
		"a root with nothing under it":    valid + "\n[locations]\ncache = \"{state}/\"\n",
		"a root, written as under itself": valid + "\n[locations]\ncache = \"{project}/.\"\n",
		"the directory of the manifest":   valid + "\n[locations]\ncache = \"{project}/.hermetic\"\n",
		"a directory in the manifest's":   valid + "\n[locations]\ncache = \"{project}/.Hermetic/cache\"\n",
		"a way out of a root":             valid + "\n[locations]\ncache = \"{shared}/../store\"\n",
		"a directory that is not clean":   valid + "\n[locations]\ncache = \"{project}/a//b\"\n",
		"a placeholder inside":            valid + "\n[locations]\ncache = \"{project}/{version}\"\n",
		"a name that is not one":          valid + "\n[locations]\n\"My Cache\" = \"{project}/cache\"\n",
		"a value that is not text":        valid + "\n[locations]\ncache = true\n",
		"a variable that refers to none": strings.Replace(valid, `MODE = "plain"`, `MODE = "{location:nowhere}"`, 1) +
			located,
		"a root named in a variable": strings.Replace(valid, `MODE = "plain"`, `MODE = "{state}/x"`, 1),
	} {
		t.Run(title, func(t *testing.T) {
			t.Parallel()

			if _, err := manifest.Parse([]byte(written)); !errors.Is(err, manifest.ErrInvalid) {
				t.Errorf("Parse = %v, want %v", err, manifest.ErrInvalid)
			}
		})
	}
}

// A location an include names is the project's too: a variable of the project
// refers to it, one named twice the same way is one, and one named two ways is
// nobody's to choose.
func TestAnIncludeNamesLocations(t *testing.T) {
	t.Parallel()

	const including = "\n[[include]]\npath = \"base.toml\"\n"

	merge := func(own, base string) (manifest.Manifest, error) {
		return parse(t, own).Merge([]manifest.Included{{Path: "base.toml", Manifest: parse(t, base)}})
	}

	base := header + "\n[locations]\ncache = \"{state}/cache\"\n"

	merged, err := merge(
		header+"env = { CACHE = \"{location:cache}\" }\n"+including+"\n[locations]\ncache = \"{state}/cache\"\ntmp = \"{project}/tmp\"\n",
		base,
	)
	if err != nil {
		t.Fatal(err)
	}

	if len(merged.Locations) != 2 || merged.Locations["cache"] != "{state}/cache" ||
		merged.Locations["tmp"] != "{project}/tmp" {
		t.Errorf("merged locations = %v", merged.Locations)
	}

	if _, err = merge(header+"env = { CACHE = \"{location:cache}\" }\n"+including, base); err != nil {
		t.Errorf("a variable that refers to an include's location: %v", err)
	}

	if _, err = merge(
		header+including+"\n[locations]\ncache = \"{shared}/cache\"\n",
		base,
	); !errors.Is(err, manifest.ErrInvalid) {
		t.Errorf("a location named two ways: %v, want %v", err, manifest.ErrInvalid)
	}

	if _, err = merge(header+"env = { CACHE = \"{location:nowhere}\" }\n"+including, base); !errors.Is(
		err,
		manifest.ErrInvalid,
	) {
		t.Errorf("a variable that refers to no location: %v, want %v", err, manifest.ErrInvalid)
	}
}
