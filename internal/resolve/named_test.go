package resolve_test

import (
	"cmp"
	"errors"
	"strings"
	"testing"

	"github.com/forkcloser/hermetic/internal/lockfile"
	"github.com/forkcloser/hermetic/internal/manifest"
	"github.com/forkcloser/hermetic/internal/releasetest"
	"github.com/forkcloser/hermetic/internal/resolve"
)

// An entry whose file is in a release of GitHub it does not name is refused
// when it is locked, with the line to write: locked, it would find no later
// version, each being asked for by the name the entry gives its release. A tag
// no entry can say stays in the source.
func TestLockRefusesAFileOfAReleaseTheEntryDoesNotName(t *testing.T) {
	t.Parallel()

	const (
		tagged  = `/releases/download/{tag}/fmt"`
		tagLine = `tag = "v{version}"` + "\n"
	)

	// With no cooldown nothing asks GitHub for the release by the entry's name
	// of it, and nothing else refuses the entry.
	const immediate = `cooldown = { "github:` + forge + `" = "0" }` + "\n"

	for name, written := range map[string]struct {
		edits   []string
		refused string
		// dated is whether the entry is one whose release GitHub knows by the
		// entry's name of it, which a cooldown asks for.
		dated bool
	}{
		"the tag said, and written as {tag}": {dated: true},
		"the tag said, and written again in the source": {
			edits: []string{tagged, `/releases/download/v{version}/fmt"`}, dated: true,
		},
		"the tag in the source alone": {
			edits:   []string{tagged, `/releases/download/v{version}/fmt"`, tagLine, ""},
			refused: `its file is in the release v1.5.0 of acme/fmt, and the entry says no tag, so that its release is 1.5.0: say the tag, tag = "v{version}", and write {tag}`,
			dated:   true,
		},
		"another tag said than the source's": {
			edits:   []string{tagged, `/releases/download/v{version}/fmt"`, tagLine, `tag = "r{version}"` + "\n"},
			refused: "the entry's tag names its release r1.5.0, and its source is a file of the release v1.5.0 of acme/fmt",
			dated:   true,
		},
		"a tag said, and the source in a release no entry can say": {
			edits:   []string{tagged, `/releases/download/fmt/{tag}/fmt"`},
			refused: "the entry's tag names its release v1.5.0, and its source is a file of the release fmt/v1.5.0 of acme/fmt",
			dated:   true,
		},
		"a tag no entry can say, in the source alone": {
			edits: []string{tagged, `/releases/download/fmt@{version}/fmt"`, tagLine, ""},
		},
		"versions read from another repository's tags": {
			edits: []string{
				tagged, `/releases/download/v{version}/fmt"`,
				tagLine, `versions = { github-tags = "acme/source" }` + "\n",
			},
		},
	} {
		for waits, cooldown := range map[string]string{"with no cooldown": immediate, "with a cooldown": ""} {
			if cooldown == "" && !written.dated {
				continue
			}

			t.Run(name+", "+waits, func(t *testing.T) {
				t.Parallel()

				rigged := newDated(t, releasetest.Release{Tag: "v1.5.0", Published: at(1)})
				rigged.publisher.Set("/"+forge+"/releases/download/fmt@1.5.0/fmt", []byte("fmt, tagged by its name"))

				text := `schema = 1
platforms = ["linux/amd64"]
` + cooldown + `
[tools.fmt]
source = "` + rigged.publisher.URL + `/` + forge + tagged + `
version = "1.5.0"
` + tagLine + `unpack = "none"
provides = { fmt = "fmt" }
opt-out.authenticity = "not signed"
`

				for at := 0; at < len(written.edits); at += 2 {
					if !strings.Contains(text, written.edits[at]) {
						t.Fatalf("the manifest has no %q", written.edits[at])
					}

					text = strings.Replace(text, written.edits[at], written.edits[at+1], 1)
				}

				parsed, err := manifest.Parse([]byte(text))
				if err != nil {
					t.Fatal(err)
				}

				_, err = rigged.resolver.Lock(t.Context(), parsed, lockfile.Lock{}, resolve.Allowed{})

				switch {
				case written.refused == "" && err != nil:
					t.Errorf("Lock: %v", err)
				case written.refused != "" && (!errors.Is(err, resolve.ErrDescription) ||
					!strings.Contains(err.Error(), written.refused)):
					t.Errorf("Lock: %v; want ErrDescription, saying %q", err, written.refused)
				}
			})
		}
	}
}

// An entry whose file is in the very release its tag names is locked, however
// the tag writes the version: not at all, twice, beside a number that is the
// same, or with a character an address escapes.
func TestLockTakesAFileOfTheReleaseTheEntryNames(t *testing.T) {
	t.Parallel()

	const immediate = `cooldown = { "github:` + forge + `" = "0" }` + "\n"

	for name, written := range map[string]struct {
		version, tag, release, source string
	}{
		"a tag of no version, written as {tag}": {
			version: "1.5.0", tag: "nightly", release: "nightly", source: "{tag}",
		},
		"a tag of no version, written out": {
			version: "1.5.0", tag: "nightly", release: "nightly", source: "nightly",
		},
		"a tag written escaped": {
			version: "1.5.0", tag: "v{version}+b1", release: "v1.5.0+b1", source: "v{version}%2Bb1",
		},
		"a tag of the version twice": {
			version: "1.5.0", tag: "{version}-{version}", release: "1.5.0-1.5.0", source: "{tag}",
		},
		"a version that the tag also writes after it": {
			version: "1", tag: "v{version}.1", release: "v1.1", source: "{tag}",
		},
		"a version that the tag also writes around it": {
			version: "5", tag: "v1.{version}.5", release: "v1.5.5", source: "{tag}",
		},
	} {
		for waits, cooldown := range map[string]string{"with no cooldown": immediate, "with a cooldown": ""} {
			t.Run(name+", "+waits, func(t *testing.T) {
				t.Parallel()

				rigged := newDated(t, releasetest.Release{Tag: written.release, Published: at(1)})

				parsed, err := manifest.Parse([]byte(`schema = 1
platforms = ["linux/amd64"]
` + cooldown + `
[tools.fmt]
source = "` + rigged.publisher.URL + `/` + forge + `/releases/download/` + written.source + `/fmt"
version = "` + written.version + `"
tag = "` + written.tag + `"
unpack = "none"
provides = { fmt = "fmt" }
opt-out.authenticity = "not signed"
`))
				if err != nil {
					t.Fatal(err)
				}

				locked, err := rigged.resolver.Lock(t.Context(), parsed, lockfile.Lock{}, resolve.Allowed{})
				if err != nil {
					t.Fatalf("Lock: %v", err)
				}

				if got := locked.Tools["fmt"].Version; got != written.version {
					t.Errorf("the lock has fmt at %q; want %q", got, written.version)
				}
			})
		}
	}
}

// A platform that writes a source of its own is held to the release the
// entry's own source is in, when its file is of the entry's repository: the
// entry says one version for every platform. A file of another
// repository is left to its source, since nothing says how that repository
// names its releases.
func TestLockRefusesAPlatformsFileOfAReleaseTheEntryDoesNotName(t *testing.T) {
	t.Parallel()

	const elsewhere = "acme/port"

	for name, written := range map[string]struct {
		// prefix is what the entry's tag writes before the version; with none
		// the entry says no tag. own is the release as the entry's source
		// writes it, {tag} when it says none. tags is the repository whose
		// tags the entry reads its versions from, in place of a tag.
		prefix, own, tags, source, refused string
	}{
		"the release the entry names, written as {tag}": {prefix: "v", source: forge + "/releases/download/{tag}/fmt"},
		"the release the entry names, written out":      {prefix: "v", source: forge + "/releases/download/v1.5.0/fmt"},
		"another release of the entry's repository": {
			prefix: "v", source: forge + "/releases/download/v1.4.0/fmt",
			refused: "the entry's source is a file of the release v1.5.0 of acme/fmt, and its source for " +
				"linux/arm64 is a file of the release v1.4.0",
		},
		"another release of the entry's repository, the entry saying no tag": {
			source: forge + "/releases/download/1.4.0/fmt",
			refused: "the entry's source is a file of the release 1.5.0 of acme/fmt, and its source for " +
				"linux/arm64 is a file of the release 1.4.0",
		},
		"a release of another repository": {prefix: "v", source: elsewhere + "/releases/download/v1.4.0/fmt"},
		"another release of the entry's repository, written in another case": {
			prefix: "v", source: "Acme/FMT/releases/download/v1.4.0/fmt",
			refused: "the entry's source is a file of the release v1.5.0 of acme/fmt, and its source for " +
				"linux/arm64 is a file of the release v1.4.0",
		},
		"another release, the entry's versions read from another repository's tags": {
			prefix: "v", own: "v{version}", tags: "acme/source", source: forge + "/releases/download/v1.4.0/fmt",
			refused: "the entry's source is a file of the release v1.5.0 of acme/fmt, and its source for " +
				"linux/arm64 is a file of the release v1.4.0",
		},
		"another release, the entry's versions read from its own repository's tags": {
			prefix: "v", own: "v{version}", tags: forge, source: forge + "/releases/download/v1.4.0/fmt",
			refused: "the entry's source is a file of the release v1.5.0 of acme/fmt, and its source for " +
				"linux/arm64 is a file of the release v1.4.0",
		},
		"the entry's release, its versions read from another repository's tags": {
			prefix: "v", own: "v{version}", tags: "acme/source", source: forge + "/releases/download/v1.5.0/fmt",
		},
		"the entry's release, which no entry can say": {
			own: "fmt@{version}", source: forge + "/releases/download/fmt@1.5.0/fmt",
		},
		"another release than the entry's, which no entry can say": {
			own: "fmt@{version}", source: forge + "/releases/download/1.5.0/fmt",
			refused: "the entry's source is a file of the release fmt@1.5.0 of acme/fmt, and its source for " +
				"linux/arm64 is a file of the release 1.5.0",
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			rigged := newDated(
				t,
				releasetest.Release{Tag: written.prefix + "1.5.0", Published: at(1)},
				releasetest.Release{Tag: written.prefix + "1.4.0", Published: at(0)},
			)
			rigged.publisher.Set("/"+elsewhere+"/releases/download/v1.4.0/fmt", []byte("fmt, ported"))
			rigged.publisher.Set("/"+forge+"/releases/download/fmt@1.5.0/fmt", []byte("fmt, tagged by its name"))

			own := cmp.Or(written.own, "{tag}")

			tagLine := ""

			switch {
			case written.tags != "":
				tagLine = `versions = { github-tags = "` + written.tags + `" }` + "\n"
			case written.prefix != "":
				tagLine = `tag = "` + written.prefix + `{version}"` + "\n"
			}

			parsed, err := manifest.Parse([]byte(`schema = 1
platforms = ["linux/amd64", "linux/arm64"]
cooldown = { "github:` + forge + `" = "0" }

[tools.fmt]
source = "` + rigged.publisher.URL + `/` + forge + `/releases/download/` + own + `/fmt"
version = "1.5.0"
` + tagLine + `unpack = "none"
provides = { fmt = "fmt" }
opt-out.authenticity = "not signed"

[tools.fmt.platform."linux/arm64"]
source = "` + rigged.publisher.URL + `/` + written.source + `"
`))
			if err != nil {
				t.Fatal(err)
			}

			_, err = rigged.resolver.Lock(t.Context(), parsed, lockfile.Lock{}, resolve.Allowed{})

			switch {
			case written.refused == "" && err != nil:
				t.Errorf("Lock: %v", err)
			case written.refused != "" && (!errors.Is(err, resolve.ErrDescription) ||
				!strings.Contains(err.Error(), written.refused)):
				t.Errorf("Lock: %v; want ErrDescription, saying %q", err, written.refused)
			}
		})
	}
}

// A platform kept at another version than the others is an entry of its own:
// two entries provide one name when no platform has both.
func TestAPlatformKeptAtAnotherVersionIsAnEntryOfItsOwn(t *testing.T) {
	t.Parallel()

	rigged := newDated(
		t,
		releasetest.Release{Tag: "v1.5.0", Published: at(1)},
		releasetest.Release{Tag: "v1.4.0", Published: at(0)},
	)

	const described = `tag = "v{version}"
unpack = "none"
provides = { fmt = "fmt" }
opt-out.authenticity = "not signed"
`

	source := `source = "` + rigged.publisher.URL + `/` + forge + `/releases/download/{tag}/fmt"` + "\n"

	parsed, err := manifest.Parse([]byte(`schema = 1
platforms = ["linux/amd64", "linux/arm64"]
cooldown = { "github:` + forge + `" = "0" }

[tools.fmt]
` + source + `version = "1.5.0"
exclude = { "linux/arm64" = "not released for it since 1.4.0" }
` + described + `
[tools.fmt-arm64]
` + source + `version = "1.4.0"
exclude = { "linux/amd64" = "the entry fmt" }
` + described))
	if err != nil {
		t.Fatal(err)
	}

	if err = parsed.Clash(); err != nil {
		t.Fatal(err)
	}

	locked, err := rigged.resolver.Lock(t.Context(), parsed, lockfile.Lock{}, resolve.Allowed{})
	if err != nil {
		t.Fatalf("Lock: %v", err)
	}

	for name, want := range map[string]struct{ version, target, release string }{
		"fmt":       {"1.5.0", "linux/amd64", "v1.5.0"},
		"fmt-arm64": {"1.4.0", "linux/arm64", "v1.4.0"},
	} {
		tool := locked.Tools[name]
		if tool.Version != want.version || len(tool.Assets) != 1 {
			t.Errorf(
				"%s is locked at %q for %d platforms; want %s for one",
				name,
				tool.Version,
				len(tool.Assets),
				want.version,
			)
		}

		for target, asset := range tool.Assets {
			if target.String() != want.target || !strings.Contains(asset.URL, "/"+want.release+"/") {
				t.Errorf("%s is locked for %s from %s; want %s, of the release %s",
					name, target, asset.URL, want.target, want.release)
			}
		}
	}
}
