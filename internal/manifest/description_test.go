package manifest_test

import (
	"errors"
	"maps"
	"strings"
	"testing"

	"github.com/forkcloser/hermetic/internal/manifest"
)

const described = `
schema = 1
platforms = ["darwin/arm64", "linux/amd64", "windows/amd64"]

[tools.fmt]
source = "https://example.org/fmt/{tag}/fmt_{version}_{os}_{arch}.{ext}"
version = "1.4.2"
tag = "v{version}"
ext = { default = "tar.gz", windows = "zip" }
provides = { fmt = "fmt_{version}/bin/fmt{exe}" }
opt-out.authenticity = "not signed"

[tools.fmt.platform."darwin/arm64"]
source = "https://example.org/fmt/{tag}/fmt_{version}_macOS_universal.pkg"
unpack = "none"
provides = { fmt = "fmt_{version}_macOS_universal.pkg" }

[tools.fmt.platform."windows/amd64"]
opt-out.emulation = "its helper is a program of .NET"
`

func TestAssetIsDescribedByPlatform(t *testing.T) {
	t.Parallel()

	fmt := parse(t, described).Tools["fmt"]

	for name, want := range map[string]manifest.Described{
		"linux/amd64": {
			URL: "https://example.org/fmt/v1.4.2/fmt_1.4.2_linux_amd64.tar.gz", Unpack: "tar.gz",
			Provides: map[string]string{"fmt": "fmt_1.4.2/bin/fmt"},
		},
		"windows/amd64": {
			URL: "https://example.org/fmt/v1.4.2/fmt_1.4.2_windows_amd64.zip", Unpack: "zip",
			Provides: map[string]string{"fmt": "fmt_1.4.2/bin/fmt.exe"},
		},
		"darwin/arm64": {
			URL: "https://example.org/fmt/v1.4.2/fmt_1.4.2_macOS_universal.pkg", Unpack: "none",
			Provides: map[string]string{"fmt": "fmt_1.4.2_macOS_universal.pkg"},
		},
	} {
		got := fmt.Asset(platformNamed(t, name))
		if got.URL != want.URL || got.Unpack != want.Unpack || !maps.Equal(got.Provides, want.Provides) {
			t.Errorf("Asset(%s) = %+v, want %+v", name, got, want)
		}
	}

	if fmt.Release() != "v1.4.2" {
		t.Errorf("Release() = %q", fmt.Release())
	}

	// One format for every platform wins over the extension.
	one := parse(t, strings.Replace(described, `tag = "v{version}"`, `unpack = "tar.xz"`, 1)).Tools["fmt"]
	if got := one.Asset(platformNamed(t, "windows/amd64")); got.Unpack != "tar.xz" ||
		got.URL != "https://example.org/fmt/1.4.2/fmt_1.4.2_windows_amd64.zip" {
		t.Errorf("with unpack for every platform: %+v", got)
	}
}

func TestParseRefusesADescription(t *testing.T) {
	t.Parallel()

	for title, change := range map[string][2]string{
		"a tag with another placeholder":   {`"v{version}"`, `"v{os}"`},
		"a tag that is a path":             {`"v{version}"`, `"releases/{version}"`},
		"an extension for no system":       {`windows = "zip"`, `beos = "zip"`},
		"an extension that is a path":      {`windows = "zip"`, `windows = "zip/../x"`},
		"{ext} and no default":             {`default = "tar.gz", `, ``},
		"neither unpack nor an extension":  {`ext = { default = "tar.gz", windows = "zip" }`, ``},
		"an unknown platform":              {`platform."darwin/arm64"`, `platform."darwin/riscv64"`},
		"a platform's source over http":    {`"https://example.org/fmt/{tag}/fmt_{version}_macOS`, `"http://example.org/fmt/{tag}/fmt_{version}_macOS`},
		"a platform that provides nothing": {`provides = { fmt = "fmt_{version}_macOS_universal.pkg" }`, `provides = {}`},
		"a platform's path that climbs":    {`fmt = "fmt_{version}_macOS_universal.pkg"`, `fmt = "../fmt"`},
		"an unknown key of a platform":     {`unpack = "none"`, `version = "2"`},
		"a platform that gives up what a tool does": {
			`opt-out.emulation = "its helper is a program of .NET"`, `opt-out.authenticity = "its helper is not signed"`,
		},
		"a platform that gives emulation up for no reason": {`"its helper is a program of .NET"`, `" "`},
		"emulation given up for every platform": {
			`opt-out.authenticity = "not signed"`,
			`opt-out.authenticity = "not signed"` + "\n" + `opt-out.emulation = "it runs everywhere"`,
		},
		"emulation given up for a platform the tool is not for": {
			`opt-out.authenticity = "not signed"`,
			`opt-out.authenticity = "not signed"` + "\n" + `exclude = { "windows/amd64" = "no build" }`,
		},
	} {
		t.Run(title, func(t *testing.T) {
			t.Parallel()

			if !strings.Contains(described, change[0]) {
				t.Fatalf("the manifest has no %q", change[0])
			}

			_, err := manifest.Parse([]byte(strings.Replace(described, change[0], change[1], 1)))
			if !errors.Is(err, manifest.ErrInvalid) {
				t.Fatalf("got %v, want an invalid manifest", err)
			}
		})
	}

	empty := described + "\n[tools.fmt.platform.\"linux/amd64\"]\n"
	if _, err := manifest.Parse([]byte(empty)); !errors.Is(err, manifest.ErrInvalid) {
		t.Fatalf("a platform that says nothing: got %v, want an invalid manifest", err)
	}
}

func TestDecisionCoversTheDescription(t *testing.T) {
	t.Parallel()

	decided := parse(t, described).Tools["fmt"].Decision()

	for title, change := range map[string][2]string{
		"another tag":                  {`"v{version}"`, `"fmt-{version}"`},
		"another extension":            {`windows = "zip"`, `windows = "tar.zst"`},
		"another source of a platform": {`macOS_universal.pkg"\nunpack`, `macOS_all.pkg"\nunpack`},
		"another format of a platform": {`unpack = "none"`, `unpack = "zip"`},
		"another path of a platform":   {`fmt = "fmt_{version}_macOS_universal.pkg"`, `fmt = "fmt.pkg"`},
		"emulation no longer given up": {
			`[tools.fmt.platform."windows/amd64"]\nopt-out.emulation = "its helper is a program of .NET"`, ``,
		},
	} {
		old := strings.ReplaceAll(change[0], `\n`, "\n")
		if !strings.Contains(described, old) {
			t.Fatalf("the manifest has no %q", old)
		}

		changed := strings.Replace(described, old, strings.ReplaceAll(change[1], `\n`, "\n"), 1)
		if parse(t, changed).Tools["fmt"].Decision() == decided {
			t.Errorf("%s decides the same", title)
		}
	}
}

func TestAPlatformGivesEmulationUp(t *testing.T) {
	t.Parallel()

	fmt := parse(t, described).Tools["fmt"]

	if !fmt.Emulates(platformNamed(t, "windows/amd64")) || fmt.Emulates(platformNamed(t, "linux/amd64")) ||
		fmt.Emulates(platformNamed(t, "darwin/arm64")) {
		t.Errorf("emulation is given up for windows/amd64 alone: %+v", fmt.Platform)
	}

	given := fmt.GivenUp()
	if len(given) != 2 || given[0].String() != "authenticity" || given[0].Reason != "not signed" ||
		given[1].String() != "emulation on windows/amd64" || given[1].Reason != "its helper is a program of .NET" {
		t.Errorf("GivenUp() = %+v", given)
	}

	// The reason is not what is decided.
	reworded := strings.Replace(described, "its helper is a program of .NET", "a 32-bit helper", 1)
	if parse(t, reworded).Tools["fmt"].Decision() != fmt.Decision() {
		t.Error("the reason emulation is given up for changes what is decided")
	}
}

const numbered = `
schema = 1
platforms = ["linux/amd64"]

[artifacts.kernel]
source = "https://example.org/pub/v{major}.x/linux-{version}.tar.xz"
version = "7.3.4"

[artifacts.kernel.authenticity.openpgp]
checksums = "https://example.org/pub/v{major}.x/sha256sums.asc"
key = "https://example.org/keys.asc"
fingerprint = "B8868C80BA62A1FFFAF5FDA9632D3A06589DA6B1"
`

func TestMajorIsTheVersionsFirstNumber(t *testing.T) {
	t.Parallel()

	target := platformNamed(t, "linux/amd64")
	kernel := parse(t, numbered).Artifacts["kernel"]

	if got := kernel.Asset(target).URL; got != "https://example.org/pub/v7.x/linux-7.3.4.tar.xz" {
		t.Errorf("source: %s", got)
	}

	if _, checksums, _ := kernel.OpenPGPSigned(target); checksums != "https://example.org/pub/v7.x/sha256sums.asc" {
		t.Errorf("checksums: %s", checksums)
	}

	// A version that begins with no number has no major to write.
	for _, version := range []string{"rc.7.3", "v7.3.4", "nightly"} {
		_, err := manifest.Parse([]byte(strings.Replace(numbered, `"7.3.4"`, `"`+version+`"`, 1)))
		if !errors.Is(err, manifest.ErrInvalid) {
			t.Errorf("version %q: got %v, want an invalid manifest", version, err)
		}
	}
}
