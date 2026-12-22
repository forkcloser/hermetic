package cli_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/forkcloser/hermetic/internal/cli"
	"github.com/forkcloser/hermetic/internal/manifest"
	"github.com/forkcloser/hermetic/internal/platform"
	"github.com/forkcloser/hermetic/internal/tooltest"
)

func TestVersionsAreListedFromARepositorysTags(t *testing.T) {
	t.Parallel()

	rigged := newRig(t)
	written := filepath.Join(rigged.project, manifest.Directory, manifest.File)

	host, err := platform.Host()
	if err != nil {
		t.Fatal(err)
	}

	rigged.publisher.Set("/repos/acme/greet/tags",
		[]byte(`[{"name":"nightly"},{"name":"v2.0.0-rc.1"},{"name":"v1.1.0"},{"name":"v1.0.0"},{"name":"docs-v9"}]`))
	rigged.publisher.Set("/greet/v1.1.0/greet-"+host.OS()+"-"+host.Arch()+tooltest.Exe(),
		tooltest.Program(t, "#!/bin/sh\necho greet 1.1.0\n"))

	// under writes the manifest with the cooldown of every origin.
	under := func(cooldown string) {
		rigged.manifest("version = \"v1.0.0\"\nversions = { github-tags = \"acme/greet\" }")

		content, err := os.ReadFile(written)
		if err != nil {
			t.Fatal(err)
		}

		changed := strings.Replace(string(content), `default = "0"`, `default = "`+cooldown+`"`, 1)
		if err := os.WriteFile(
			written,
			[]byte(changed),
			0o644,
		); err != nil {
			t.Fatal(err)
		}
	}

	// A tag has no date: under a cooldown the latest is named, and not taken.
	under("0")
	rigged.must("lock")
	under("3d")

	const undated = "v1.1.0 is the latest acme/greet tagged, and a tag has no date"

	if got := rigged.must("outdated"); !strings.Contains(got, "greet v1.0.0: ") || !strings.Contains(got, undated) ||
		!strings.Contains(got, "hermetic update greet@v1.1.0") {
		t.Errorf("outdated, under a cooldown: %q", got)
	}

	if ran := rigged.hermetic(rigged.environ(), "update"); ran.status != 0 || !strings.Contains(ran.stderr, undated) {
		t.Errorf("update, under a cooldown: %+v", ran)
	}

	if ran := rigged.hermetic(rigged.environ(), "update", "greet"); ran.status != cli.ExitFailure {
		t.Errorf("update greet, under a cooldown: %+v; want exit %d", ran, cli.ExitFailure)
	}

	if content, err := os.ReadFile(written); err != nil || !strings.Contains(string(content), `version = "v1.0.0"`) {
		t.Errorf("an update that took nothing rewrote the manifest: %v\n%s", err, content)
	}

	// With none, it is taken.
	under("0")

	if got := rigged.must("outdated"); got != "greet v1.0.0 → v1.1.0\n" {
		t.Errorf("outdated, with no cooldown: %q", got)
	}

	if got := rigged.must("update"); got != "greet v1.0.0 → v1.1.0\n" {
		t.Errorf("update, with no cooldown: %q", got)
	}

	if got := rigged.must("outdated"); got != "greet v1.1.0 is the latest\n" {
		t.Errorf("outdated, once updated: %q", got)
	}

	rigged.manifest("version = \"v1.0.0\"\nversions = { github-tags = \"not a repository\" }")

	if invalid := rigged.hermetic(rigged.environ(), "list"); invalid.status != cli.ExitFailure ||
		!strings.Contains(invalid.stderr, "versions.github-tags") {
		t.Errorf("versions that name no repository: %+v", invalid)
	}
}
