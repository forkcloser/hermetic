package describe_test

import (
	"errors"
	"maps"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/forkcloser/hermetic/internal/describe"
	"github.com/forkcloser/hermetic/internal/platform"
)

func platforms(t *testing.T, names ...string) []platform.Platform {
	t.Helper()

	parsed := make([]platform.Platform, len(names))

	for i, name := range names {
		target, err := platform.Parse(name)
		if err != nil {
			t.Fatal(err)
		}

		parsed[i] = target
	}

	return parsed
}

func TestRecognise(t *testing.T) {
	t.Parallel()

	everywhere := []string{"darwin/arm64", "linux/amd64", "linux/arm64", "windows/amd64"}

	for name, test := range map[string]struct {
		version, tag string
		files        []string
		on           []string
		want         describe.Description
		differs      map[string]describe.Differing
	}{
		"hermetic's own names, one extension": {
			version: "8.23.0.5", tag: "v8.23.0.5", on: everywhere,
			files: []string{
				"curl_8.23.0.5_darwin_arm64.tar.gz", "curl_8.23.0.5_linux_amd64.tar.gz",
				"curl_8.23.0.5_linux_arm64.tar.gz", "curl_8.23.0.5_windows_amd64.tar.gz",
				"checksums.txt", "checksums.txt.sigstore.json", "curl_8.23.0.5_linux_amd64.tar.gz.sha256",
			},
			want: describe.Description{Source: "curl_{version}_{os}_{arch}.tar.gz", Unpack: "tar.gz"},
		},
		"the publisher's names, a zip for Windows": {
			version: "1.59.0", tag: "1.59.0", on: everywhere,
			files: []string{
				"just-1.59.0-aarch64-apple-darwin.tar.gz", "just-1.59.0-x86_64-apple-darwin.tar.gz",
				"just-1.59.0-x86_64-unknown-linux-musl.tar.gz", "just-1.59.0-aarch64-unknown-linux-musl.tar.gz",
				"just-1.59.0-x86_64-pc-windows-msvc.zip", "just-1.59.0-aarch64-pc-windows-msvc.zip",
				"SHA256SUMS", "CHANGELOG.md",
			},
			want: describe.Description{
				Source: "just-{version}-{arch}-{os}.{ext}",
				Ext:    map[string]string{"default": "tar.gz", "windows": "zip"},
				OS: map[string]string{
					"darwin": "apple-darwin", "linux": "unknown-linux-musl", "windows": "pc-windows-msvc",
				},
				Arch: map[string]string{"amd64": "x86_64", "arm64": "aarch64"},
			},
		},
		"the static build before the other, and a tag in the name": {
			version: "2.1.0", tag: "tool-2.1.0", on: []string{"linux/amd64", "linux/arm64-musl"},
			files: []string{
				"tool-2.1.0-x86_64-unknown-linux-gnu.tar.xz", "tool-2.1.0-x86_64-unknown-linux-musl.tar.xz",
				"tool-2.1.0-aarch64-unknown-linux-gnu.tar.xz", "tool-2.1.0-aarch64-unknown-linux-musl.tar.xz",
			},
			want: describe.Description{
				Source: "{tag}-{arch}-{os}.tar.xz", Unpack: "tar.xz",
				OS:   map[string]string{"linux": "unknown-linux-musl"},
				Arch: map[string]string{"amd64": "x86_64", "arm64": "aarch64"},
			},
		},
		"a file that is the tool": {
			version: "0.9.1", tag: "v0.9.1", on: []string{"linux/amd64", "windows/amd64", "darwin/arm64"},
			files: []string{
				"tool-linux-amd64", "tool-windows-amd64.exe", "tool-darwin-arm64", "tool-linux-amd64.sig",
				"tool-linux-amd64.deb",
			},
			want: describe.Description{Source: "tool-{os}-{arch}{exe}", Unpack: "none"},
		},
		"one platform named another way": {
			version: "3.0.0", tag: "v3.0.0", on: []string{"linux/amd64", "linux/arm64", "darwin/arm64"},
			files: []string{
				"fmt_3.0.0_linux_amd64.tar.gz", "fmt_3.0.0_linux_arm64.tar.gz", "fmt-3.0.0-macos-arm64.zip",
			},
			want: describe.Description{Source: "fmt_{version}_{os}_{arch}.tar.gz", Unpack: "tar.gz"},
			differs: map[string]describe.Differing{
				"darwin/arm64": {Source: "fmt-{version}-macos-arm64.zip", Unpack: "zip"},
			},
		},
		"an extension that is no format's name, beside one that is": {
			version: "1.0.0", tag: "v1.0.0", on: []string{"linux/amd64", "windows/amd64"},
			files: []string{"x_1.0.0_linux_amd64.tgz", "x_1.0.0_windows_amd64.zip"},
			want:  describe.Description{Source: "x_{version}_{os}_{arch}.zip", Unpack: "zip"},
			differs: map[string]describe.Differing{
				"linux/amd64": {Source: "x_{version}_linux_amd64.tgz", Unpack: "tar.gz"},
			},
		},
		"that extension on every file the others are named like": {
			version: "1.0.0", tag: "v1.0.0", on: []string{"windows/amd64", "linux/amd64", "linux/arm64"},
			files: []string{"x-win64-x64.zip", "x_1.0.0_linux_amd64.tgz", "x_1.0.0_linux_arm64.tgz"},
			want:  describe.Description{Source: "x_{version}_{os}_{arch}.tgz", Unpack: "tar.gz"},
			differs: map[string]describe.Differing{
				"windows/amd64": {Source: "x-win64-x64.zip", Unpack: "zip"},
			},
		},
		"an extension that is no format's name": {
			version: "1.0.0", tag: "v1.0.0", on: []string{"linux/amd64", "darwin/arm64"},
			files: []string{"x_1.0.0_Linux_x86_64.tgz", "x_1.0.0_Darwin_arm64.tgz"},
			want: describe.Description{
				Source: "x_{version}_{os}_{arch}.tgz", Unpack: "tar.gz",
				OS:   map[string]string{"linux": "Linux", "darwin": "Darwin"},
				Arch: map[string]string{"amd64": "x86_64"},
			},
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			got, err := describe.Recognise(test.version, test.tag, test.files, platforms(t, test.on...))
			if err != nil {
				t.Fatal(err)
			}

			differs := map[string]describe.Differing{}
			for target, each := range got.Differs {
				differs[target.String()] = each
			}

			if got.Source != test.want.Source || got.Unpack != test.want.Unpack ||
				!maps.Equal(got.Ext, test.want.Ext) || !maps.Equal(got.OS, test.want.OS) ||
				!maps.Equal(got.Arch, test.want.Arch) || !reflect.DeepEqual(differs, orEmpty(test.differs)) {
				t.Errorf("Recognise = %+v\nwant %+v, differing %+v", got, test.want, test.differs)
			}

			if len(got.Files) != len(test.on) {
				t.Errorf("Files = %v, want one for each of %v", got.Files, test.on)
			}
		})
	}
}

func orEmpty(differs map[string]describe.Differing) map[string]describe.Differing {
	if differs == nil {
		return map[string]describe.Differing{}
	}

	return differs
}

func TestRecogniseRefusesAPlatformWithNoFile(t *testing.T) {
	t.Parallel()

	_, err := describe.Recognise("1.0.0", "v1.0.0",
		[]string{"tool_1.0.0_linux_amd64.tar.gz", "tool_1.0.0_darwin_arm64e.tar.gz", "tool_1.0.0_darwin_arm64.deb"},
		platforms(t, "linux/amd64", "darwin/arm64"))
	if !errors.Is(err, describe.ErrUnrecognised) {
		t.Errorf("Recognise = %v, want ErrUnrecognised", err)
	}
}

func TestBesideNamesTheFileOfAnotherPlatform(t *testing.T) {
	t.Parallel()

	target := func(name string) platform.Platform {
		parsed, err := platform.Parse(name)
		if err != nil {
			t.Fatal(err)
		}

		return parsed
	}

	// The same platform is the name given, and nothing else.
	same, ok := describe.Beside("fmt_1.4.2_Linux_x86_64.tar.gz", "1.4.2", target("linux/amd64"))
	if !ok || len(same) != 1 || same[0] != "fmt_1.4.2_Linux_x86_64.tar.gz" {
		t.Errorf("the same platform: %v, %v", same, ok)
	}

	// Another system keeps the architecture as this publisher writes it, and
	// is spelt each way publishers do, capitalised as this one does.
	darwin, ok := describe.Beside("fmt_1.4.2_Linux_aarch64.tar.gz", "1.4.2", target("darwin/arm64"))
	if !ok || len(darwin) == 0 || !slices.Contains(darwin, "fmt_1.4.2_Darwin_aarch64.tar.gz") ||
		!slices.Contains(darwin, "fmt_1.4.2_macOS_aarch64.tar.gz") ||
		!strings.HasSuffix(darwin[0], "_aarch64.tar.gz") {
		t.Errorf("darwin/arm64: %v, %v", darwin, ok)
	}

	// A publisher who capitalises nothing else still writes macOS as Apple
	// does.
	lower, _ := describe.Beside("fmt_1.4.2_linux_x86_64.tar.gz", "1.4.2", target("darwin/arm64"))
	if !slices.Contains(lower, "fmt_1.4.2_macOS_arm64.tar.gz") ||
		!slices.Contains(lower, "fmt_1.4.2_darwin_aarch64.tar.gz") ||
		slices.Contains(lower, "fmt_1.4.2_Darwin_arm64.tar.gz") {
		t.Errorf("darwin/arm64 beside a name in lower case: %v", lower)
	}

	// Windows may zip what the others tar, and a bare program ends in .exe.
	windows, _ := describe.Beside("fmt_1.4.2_linux_arm64.tar.gz", "1.4.2", target("windows/arm64"))
	if !slices.Contains(windows, "fmt_1.4.2_windows_arm64.zip") ||
		!slices.Contains(windows, "fmt_1.4.2_windows_arm64.tar.gz") {
		t.Errorf("windows/arm64: %v", windows)
	}

	bare, _ := describe.Beside("fmt-linux-amd64", "1.4.2", target("windows/amd64"))
	if !slices.Contains(bare, "fmt-windows-amd64.exe") {
		t.Errorf("a bare program on windows: %v", bare)
	}

	// A name that says no platform has no other.
	if names, ok := describe.Beside("fmt-1.4.2.tar.gz", "1.4.2", target("linux/amd64")); ok {
		t.Errorf("a name with no platform: %v", names)
	}
}
