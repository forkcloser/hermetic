package manifest_test

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/forkcloser/hermetic/internal/manifest"
)

const day = 24 * time.Hour

func TestCooldown(t *testing.T) {
	t.Parallel()

	if got := parse(t, described).CooldownOf("github:acme/fmt"); got != 3*day {
		t.Errorf("a manifest that says nothing: %s", got)
	}

	cooled := parse(t, strings.Replace(described, "schema = 1", `schema = 1
cooldown = { default = "7d", "github:acme/*" = "12h", "github:acme/fmt" = "0", "github:*" = "2d", "https://go.dev" = "1d" }`, 1))

	for origin, want := range map[string]time.Duration{
		"github:acme/fmt":     0,
		"github:acme/query":   12 * time.Hour,
		"github:other/fmt":    2 * day,
		"https://go.dev":      day,
		"https://example.org": 7 * day,
		// The key of the others is not an origin.
		"default": 7 * day,
	} {
		if got := cooled.CooldownOf(origin); got != want {
			t.Errorf("%s: got %s, want %s", origin, got, want)
		}
	}

	for _, line := range []string{
		`cooldown = { default = "3" }`,
		`cooldown = { default = "3 days" }`,
		`cooldown = { default = "-1d" }`,
		`cooldown = { default = "1w" }`,
		`cooldown = { "acme/fmt" = "0" }`,
		`cooldown = { "http://example.org" = "0" }`,
		`cooldown = "3d"`,
	} {
		_, err := manifest.Parse([]byte(strings.Replace(described, "schema = 1", "schema = 1\n"+line, 1)))
		if !errors.Is(err, manifest.ErrInvalid) {
			t.Errorf("%s: got %v, want ErrInvalid", line, err)
		}
	}
}

func TestVersionOf(t *testing.T) {
	t.Parallel()

	prefixed := parse(t, described).Tools["fmt"]
	bare := parse(t, strings.Replace(described, "tag = \"v{version}\"\n", "", 1)).Tools["fmt"]
	wrapped := parse(t, strings.Replace(described, `"v{version}"`, `"fmt-{version}-final"`, 1)).Tools["fmt"]

	for _, test := range []struct {
		tool    manifest.Tool
		tag     string
		version string
	}{
		{prefixed, "v1.5.0", "1.5.0"},
		{prefixed, "1.5.0", ""},
		{prefixed, "v", ""},
		{prefixed, "v../x", ""},
		{bare, "1.5.0", "1.5.0"},
		{bare, "v1.5.0", "v1.5.0"},
		{bare, "a tag", ""},
		{wrapped, "fmt-1.5.0-final", "1.5.0"},
		{wrapped, "fmt-1.5.0", ""},
	} {
		got, named := test.tool.VersionOf(test.tag)
		if named != (test.version != "") || (named && got != test.version) {
			t.Errorf("%s under %q: got %q, %v; want %q", test.tag, test.tool.Tag, got, named, test.version)
		}
	}
}
