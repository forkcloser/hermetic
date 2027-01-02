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

// A tool at a version hermetic reads as a pre-release, a date here, is not
// told it is at the latest while a later one is tagged: update and outdated
// name it, and the command that takes it.
func TestAToolAtADateIsToldOfTheNextOne(t *testing.T) {
	t.Parallel()

	rigged := newRig(t)

	host, err := platform.Host()
	if err != nil {
		t.Fatal(err)
	}

	rigged.publisher.Set("/repos/acme/greet/tags",
		[]byte(`[{"name":"v2026-12-01"},{"name":"v2026-11-01"},{"name":"v2026-10-01"},{"name":"v2025-01-01"}]`))

	for _, dated := range []string{"v2026-10-01", "v2026-12-01"} {
		rigged.publisher.Set("/greet/"+dated+"/greet-"+host.OS()+"-"+host.Arch()+tooltest.Exe(),
			tooltest.Program(t, "#!/bin/sh\necho greet "+dated+"\n"))
	}

	rigged.manifest("version = \"v2026-10-01\"\nversions = { github-tags = \"acme/greet\" }")
	rigged.must("lock")

	const told = "greet v2026-10-01 is not for general use (a pre-release, by its name or its publisher's word), " +
		"and no later version is: an update takes none. v2026-12-01 is later; to take it: " +
		"hermetic update greet@v2026-12-01"

	if got := rigged.must("outdated"); got != told+"\n" {
		t.Errorf("outdated: %q; want %q", got, told)
	}

	for _, arguments := range [][]string{{"update"}, {"update", "greet"}} {
		ran := rigged.hermetic(rigged.environ(), arguments...)
		if ran.status != 0 || ran.stdout != "" || !strings.Contains(ran.stderr, told) {
			t.Errorf("%v: %+v; want nothing taken, and %q", arguments, ran, told)
		}
	}

	// Under a cooldown the command that takes it gives the cooldown up, and a
	// tag has no date: that is said with the command.
	written := filepath.Join(rigged.project, manifest.Directory, manifest.File)

	content, err := os.ReadFile(written)
	if err != nil {
		t.Fatal(err)
	}

	cooled := strings.Replace(string(content), `default = "0"`, `default = "3d"`, 1)
	if err := os.WriteFile(written, []byte(cooled), 0o644); err != nil {
		t.Fatal(err)
	}

	const undated = "v2026-12-01 is later, and nothing dates it, so the cooldown of 3 days cannot be checked; " +
		"to take it: hermetic update greet@v2026-12-01\n"

	if got := rigged.must("outdated"); !strings.HasSuffix(got, undated) {
		t.Errorf("outdated, under a cooldown: %q; want it to end %q", got, undated)
	}

	if err := os.WriteFile(written, content, 0o644); err != nil {
		t.Fatal(err)
	}

	if got := rigged.must("update", "greet@v2026-12-01"); got != "greet v2026-10-01 → v2026-12-01\n" {
		t.Errorf("update, with the version named: %q", got)
	}

	if got := rigged.must("outdated"); got != "greet v2026-12-01 is the latest\n" {
		t.Errorf("outdated, once at the last date: %q", got)
	}
}
