package lockfile_test

import (
	"bytes"
	"errors"
	"strings"
	"testing"
	"unicode"

	"github.com/forkcloser/hermetic/internal/digest"
	"github.com/forkcloser/hermetic/internal/lockfile"
	"github.com/forkcloser/hermetic/internal/manifest"
	"github.com/forkcloser/hermetic/internal/platform"
	"github.com/forkcloser/hermetic/internal/store"
)

const project = `
schema = 1
platforms = ["darwin/arm64", "linux/amd64"]

[tools.fmt]
source = "https://example.org/fmt/{version}/fmt_{os}_{arch}.tar.gz"
version = "v1.4.2"
unpack = "tar.gz"
provides = { fmt = "bin/fmt" }
outside-links = ["etc/mtab", "dev/fd"]
opt-out.authenticity = "not signed"

[tools.query]
source = "https://example.org/query/{version}/query-{os}-{arch}"
version = "v0.9.0"
unpack = "none"
provides = { query = "query-{os}-{arch}", "q.exe" = "query-{os}-{arch}" }
opt-out.authenticity = "not signed"
`

func parseManifest(t *testing.T, content string) manifest.Manifest {
	t.Helper()

	parsed, err := manifest.Parse([]byte(content))
	if err != nil {
		t.Fatal(err)
	}

	return parsed
}

// locked is a lock resolved for a manifest: every tool, every platform, with
// digests made up from the URL.
func locked(t *testing.T, from manifest.Manifest) lockfile.Lock {
	t.Helper()

	lock := lockfile.Lock{Tools: map[string]lockfile.Tool{}}

	for name, entry := range from.Tools {
		assets := map[platform.Platform]lockfile.Asset{}

		for _, target := range from.Platforms {
			described := entry.Asset(target)
			url := described.URL
			assets[target] = lockfile.Asset{
				URL: url, Digest: digest.Of([]byte(url)), Size: int64(len(url)),
				Unpack: store.Format(described.Unpack), Tree: digest.Of([]byte("tree of " + url)),
				Provides: described.Provides, OutsideLinks: entry.OutsideLinks,
			}
		}

		lock.Tools[name] = lockfile.Tool{Version: entry.Version, Decision: entry.Decision(), Assets: assets}
	}

	return lock
}

func TestRenderIsCanonical(t *testing.T) {
	t.Parallel()

	lock := locked(t, parseManifest(t, project))
	rendered := string(lock.Render())

	want := `# Written by hermetic, from the manifest beside it. Do not edit: ` + "`hermetic lock`" + ` rewrites it.
schema = 1

[tools.fmt]
version = "v1.4.2"
decision = "` + lock.Tools["fmt"].Decision.String() + `"

[tools.fmt.platforms."darwin/arm64"]
url = "https://example.org/fmt/v1.4.2/fmt_darwin_arm64.tar.gz"
digest = "` + digest.Of([]byte("https://example.org/fmt/v1.4.2/fmt_darwin_arm64.tar.gz")).String() + `"
size = 54
unpack = "tar.gz"
tree = "` + digest.Of([]byte("tree of https://example.org/fmt/v1.4.2/fmt_darwin_arm64.tar.gz")).String() + `"
provides = { fmt = "bin/fmt" }
`

	if !strings.HasPrefix(rendered, want) {
		t.Errorf("the lock renders as\n%s\nwant it to start with\n%s", rendered, want)
	}

	if !strings.Contains(rendered, `provides = { "q.exe" = "query-linux-amd64", query = "query-linux-amd64" }`) {
		t.Errorf("names are not sorted, or not quoted where TOML needs it:\n%s", rendered)
	}

	if strings.Index(rendered, "[tools.fmt]") > strings.Index(rendered, "[tools.query]") ||
		strings.Index(rendered, `"darwin/arm64"`) > strings.Index(rendered, `"linux/amd64"`) {
		t.Errorf("tools or platforms are out of order:\n%s", rendered)
	}
}

func TestParseReadsWhatRenderWrites(t *testing.T) {
	t.Parallel()

	from := parseManifest(t, project)
	lock := locked(t, from)

	read, err := lockfile.Parse(lock.Render())
	if err != nil {
		t.Fatal(err)
	}

	if !bytes.Equal(read.Render(), lock.Render()) {
		t.Errorf("a lock read back renders differently:\n%s\nwas\n%s", read.Render(), lock.Render())
	}

	if err := read.Check(from); err != nil {
		t.Errorf("a lock read back is stale: %v", err)
	}
}

func TestEvidenceIsRecorded(t *testing.T) {
	t.Parallel()

	lock := locked(t, parseManifest(t, project))

	vouched := lock.Tools["fmt"]
	vouched.Evidence, vouched.Provenance = []string{"attestation", "sigstore"}, true
	lock.Tools["fmt"] = vouched

	rendered := string(lock.Render())
	if !strings.Contains(rendered, "evidence = [\"attestation\", \"sigstore\"]\nprovenance = true\n") {
		t.Fatalf("the lock does not say what was verified:\n%s", rendered)
	}

	read, err := lockfile.Parse(lock.Render())
	if err != nil {
		t.Fatal(err)
	}

	if got := read.Tools["fmt"]; len(got.Evidence) != 2 || !got.Provenance ||
		!bytes.Equal(read.Render(), lock.Render()) {
		t.Errorf("read back: %+v", got)
	}
}

func TestParseRefuses(t *testing.T) {
	t.Parallel()

	valid := string(locked(t, parseManifest(t, project)).Render())

	replaced := func(old, replacement string) string {
		if !strings.Contains(valid, old) {
			t.Fatalf("the valid lock does not hold %q", old)
		}

		return strings.Replace(valid, old, replacement, 1)
	}

	for title, content := range map[string]string{
		"not TOML":                    "schema = ",
		"another schema":              replaced("schema = 1", "schema = 2"),
		"an unknown key":              replaced("schema = 1", "schema = 1\nextra = true"),
		"a key in another case":       replaced("schema = 1", "Schema = 1"),
		"no version":                  replaced(`version = "v1.4.2"`, `version = ""`),
		"an outside link that climbs": replaced(`outside-links = ["dev/fd", "etc/mtab"]`, `outside-links = ["../dev/fd"]`),
		"a malformed decision":        replaced(`decision = "sha256:`, `decision = "sha512:`),
		"an unknown platform":         replaced(`platforms."darwin/arm64"`, `platforms."darwin/riscv64"`),
		"a URL over http":             replaced(`url = "https://`, `url = "http://`),
		"a malformed digest":          replaced(`digest = "sha256:`, `digest = "`),
		"no size":                     replaced("size = 54", "size = 0"),
		"an unknown format":           replaced(`unpack = "tar.gz"`, `unpack = "rar"`),
		"a malformed tree":            replaced(`tree = "sha256:`, `tree = "md5:`),
		"nothing provided":            replaced(`provides = { fmt = "bin/fmt" }`, "provides = {}"),
		"a provided name, a path":     replaced(`{ fmt = "bin/fmt" }`, `{ "bin/fmt" = "bin/fmt" }`),
		"a provided path, climbing":   replaced(`{ fmt = "bin/fmt" }`, `{ fmt = "../../bin/sh" }`),
		"a provided path, absolute":   replaced(`{ fmt = "bin/fmt" }`, `{ fmt = "/bin/sh" }`),
		"a provided path, not clean":  replaced(`{ fmt = "bin/fmt" }`, `{ fmt = "bin/../../sh" }`),
		"an unknown kind of evidence": replaced(`version = "v1.4.2"`, "version = \"v1.4.2\"\nevidence = [\"word\"]"),
		"provenance of no evidence":   replaced(`version = "v1.4.2"`, "version = \"v1.4.2\"\nprovenance = true"),
		"a line break in a path":      replaced(`{ fmt = "bin/fmt" }`, `{ fmt = "bin/fmt\n  provides  sh" }`),
		"a line separator in a URL":   replaced(`url = "https://example.org/`, `url = "https://example.org/\u2028url  https://example.org/`),
		"an override in a version":    replaced(`version = "v1.4.2"`, `version = "v1.4.2\u202E"`),
		"a tab in a tool's name":      strings.ReplaceAll(valid, "tools.fmt", `tools."fmt\tquery"`),
	} {
		t.Run(title, func(t *testing.T) {
			t.Parallel()

			if _, err := lockfile.Parse([]byte(content)); !errors.Is(err, lockfile.ErrInvalid) {
				t.Errorf("Parse = %v, want ErrInvalid", err)
			}
		})
	}
}

// The reader refuses some documents before their text is looked at, and names
// a key as the document writes it.
func TestARefusalCarriesNoCharacterThatDrawsNothing(t *testing.T) {
	t.Parallel()

	valid := string(locked(t, parseManifest(t, project)).Render())

	for title, content := range map[string]string{
		"a key the lock does not have": "\"x\\nresolved: every tool\" = 1\n" + valid,
		"a key that moves a terminal":  "\"x\\u001B[2K\\u001B[1A\" = 1\n" + valid,
		"a string":                     strings.Replace(valid, `version = "v1.4.2"`, `version = "v1.4.2\nversion = v9"`, 1),
	} {
		t.Run(title, func(t *testing.T) {
			t.Parallel()

			_, err := lockfile.Parse([]byte(content))
			if !errors.Is(err, lockfile.ErrInvalid) {
				t.Fatalf("Parse = %v, want ErrInvalid", err)
			}

			if said := err.Error(); strings.ContainsFunc(
				said,
				func(char rune) bool { return !unicode.IsGraphic(char) },
			) {
				t.Errorf("the refusal carries a character that draws nothing: %q", said)
			}
		})
	}
}

func TestCheck(t *testing.T) {
	t.Parallel()

	lock := locked(t, parseManifest(t, project))

	if err := lock.Check(parseManifest(t, project)); err != nil {
		t.Fatalf("a lock checked against its own manifest: %v", err)
	}

	for title, test := range map[string]struct {
		old, replacement string
		names            string
	}{
		"a version bumped":    {`version = "v1.4.2"`, `version = "v1.4.3"`, "fmt changed"},
		"a source changed":    {"example.org/query/", "example.org/q/", "query changed"},
		"a link accepted":     {`unpack = "none"`, "unpack = \"none\"\noutside-links = [\"dev/fd\"]", "query changed"},
		"a platform added":    {`"linux/amd64"]`, `"linux/amd64", "linux/arm64"]`, "fmt is not locked for linux/arm64"},
		"a tool added":        {"[tools.query]", "[tools.other]\nsource = \"https://example.org/o\"\nversion = \"v1\"\nunpack = \"none\"\nprovides = { o = \"o\" }\n\n[tools.query]", "other is not in the lock"},
		"a tool removed":      {"[tools.query]", "[tools.renamed]", "query is in the lock and no longer in the manifest"},
		"a tool renamed only": {"[tools.fmt]", "[tools.format]", "format is not in the lock"},
	} {
		changed := parseManifest(t, strings.Replace(project, test.old, test.replacement, 1))

		err := lock.Check(changed)
		if err == nil || !errors.Is(err, lockfile.ErrStale) {
			t.Errorf("%s: Check = %v, want ErrStale", title, err)

			continue
		}

		if !strings.Contains(err.Error(), test.names) || !strings.Contains(err.Error(), "hermetic lock") {
			t.Errorf("%s: the error does not say %q and how to resolve it: %v", title, test.names, err)
		}
	}

	// What the lock does not depend on.
	for title, change := range map[string][2]string{
		"an opt-out's reason": {`"not signed"`, `"unsigned upstream"`},
		"a platform removed":  {`"darwin/arm64", `, ""},
	} {
		if err := lock.Check(parseManifest(t, strings.Replace(project, change[0], change[1], 1))); err != nil {
			t.Errorf("%s made the lock stale: %v", title, err)
		}
	}
}
