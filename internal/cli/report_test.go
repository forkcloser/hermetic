package cli_test

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"unicode"

	"github.com/forkcloser/hermetic/internal/cli"
	"github.com/forkcloser/hermetic/internal/digest"
	"github.com/forkcloser/hermetic/internal/lockfile"
	"github.com/forkcloser/hermetic/internal/manifest"
	"github.com/forkcloser/hermetic/internal/platform"
	"github.com/forkcloser/hermetic/internal/root"
)

// decode reads what a command reported with --json.
func decode[T any](t *testing.T, reported string) T {
	t.Helper()

	var into T

	decoder := json.NewDecoder(strings.NewReader(reported))
	decoder.DisallowUnknownFields()

	if err := decoder.Decode(&into); err != nil {
		t.Fatalf("not the JSON expected: %v\n%s", err, reported)
	}

	return into
}

type given struct {
	Protection string `json:"protection"`
	Reason     string `json:"reason"`
}

type listed struct {
	Name     string   `json:"name"`
	Version  string   `json:"version"`
	GivesUp  []given  `json:"givesUp"`
	Evidence []string `json:"evidence"`
	Locked   bool     `json:"locked"`

	Provenance bool      `json:"provenance"`
	Trusts     []trusted `json:"trusts"`
}

type trusted struct {
	Evidence     string `json:"evidence"`
	Signer       string `json:"signer"`
	Issuer       string `json:"issuer"`
	Repository   string `json:"repository"`
	RepositoryID int64  `json:"repositoryId"`
	OwnerID      int64  `json:"ownerId"`
	Ref          string `json:"ref"`
	Runners      string `json:"runners"`
}

// listedHost is a program of the host, as list --json writes it.
type listedHost struct {
	Name string `json:"name"`
	File string `json:"file"`
}

func TestList(t *testing.T) {
	t.Parallel()

	rigged := newRig(t)

	want := "greet\tv1.0.0\tgives up authenticity\tvouched for by its digest alone"
	if got := rigged.must("list"); got != want+"\tnot locked\n"+hostShellListed() {
		t.Errorf("list before lock: %q", got)
	}

	rigged.must("lock")

	if got := rigged.must("list"); got != want+"\n"+hostShellListed() {
		t.Errorf("list: %q; want %q", got, want)
	}

	report := decode[struct {
		Schema    int          `json:"schema"`
		Tools     []listed     `json:"tools"`
		Artifacts []listed     `json:"artifacts"`
		Host      []listedHost `json:"host"`
		Settles   []any        `json:"settles"`
	}](t, rigged.must("list", "--json"))

	// What the project names of this host is listed with the file it runs.
	if len(report.Host) != 1 ||
		!strings.HasPrefix(hostShellListed(), report.Host[0].Name+"\t"+report.Host[0].File+"\t") {
		t.Errorf("list --json, the host's programs: %+v", report.Host)
	}

	if report.Schema != 1 || len(report.Tools) != 1 || !report.Tools[0].Locked ||
		len(report.Tools[0].GivesUp) != 1 || report.Tools[0].GivesUp[0].Protection != "authenticity" ||
		report.Tools[0].GivesUp[0].Reason != "a test's tool, signed by nobody" {
		t.Errorf("list --json: %+v", report)
	}

	// A stale project still reports, and says which tool is at fault.
	rigged.manifest(`version = "v1.0.1"`)

	if got := rigged.must("list"); got != strings.Replace(want, "v1.0.0", "v1.0.1", 1)+
		"\tnot locked\n"+hostShellListed() {
		t.Errorf("list on a stale project: %q", got)
	}
}

type provided struct {
	Name   string `json:"name"`
	Path   string `json:"path"`
	Digest string `json:"digest"`
}

type shownPlatform struct {
	Platform  string     `json:"platform"`
	Host      bool       `json:"host"`
	URL       string     `json:"url"`
	Digest    string     `json:"digest"`
	Size      int64      `json:"size"`
	Unpack    string     `json:"unpack"`
	Tree      string     `json:"tree"`
	Installed bool       `json:"installed"`
	Provides  []provided `json:"provides"`
}

type shown struct {
	Schema    int             `json:"schema"`
	Tool      listed          `json:"tool"`
	Source    string          `json:"source"`
	Platforms []shownPlatform `json:"platforms"`
}

func TestShow(t *testing.T) {
	t.Parallel()

	rigged := newRig(t)
	rigged.must("lock")

	host, err := platform.Host()
	if err != nil {
		t.Fatal(err)
	}

	report := decode[shown](t, rigged.must("show", "--json", "greet"))

	if report.Tool.Name != "greet" || report.Tool.Version != "v1.0.0" || !report.Tool.Locked ||
		len(report.Platforms) != 1 {
		t.Fatalf("show --json: %+v", report)
	}

	// The file is the one the publisher served, so its digest is that content's.
	only := report.Platforms[0]
	if only.Platform != host.String() || !only.Host || !only.Installed || only.Size != int64(len(greeting(t))) ||
		only.Digest != digest.Of(greeting(t)).String() || len(only.Provides) != 1 ||
		only.Provides[0].Digest != digest.Of(greeting(t)).String() {
		t.Errorf("show --json, the host's platform: %+v", only)
	}

	text := rigged.must("show", "greet")
	for _, want := range []string{
		"greet v1.0.0\n",
		"gives up\tauthenticity: a test's tool, signed by nobody\n",
		host.String() + " (this host)\n",
		"\tin the store\n",
		"  provides\tgreet\t",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("show does not say %q:\n%s", want, text)
		}
	}

	unknown := rigged.hermetic(rigged.environ(), "show", "absent")
	if unknown.status != cli.ExitUnknown || !strings.Contains(unknown.stderr, `"absent"`) ||
		!strings.Contains(unknown.stderr, "greet") {
		t.Errorf("show of a tool the project does not have: %+v", unknown)
	}
}

// A lock is a file of the project as its manifest is, and show writes what it
// says.
func TestShowWritesNoLineALockMakesUp(t *testing.T) {
	t.Parallel()

	for title, forge := range map[string]func(lock string) string{
		"in the path of what a tool provides": func(lock string) string {
			return strings.Replace(lock, `provides = { greet = "`, `provides = { greet = "made\n  provides\tsh\t/bin/sh/`, 1)
		},
		"in a URL": func(lock string) string {
			return strings.Replace(lock, `url = "https://`, `url = "https://elsewhere.example/\u2028  url     https://`, 1)
		},
	} {
		t.Run(title, func(t *testing.T) {
			t.Parallel()

			rigged := newRig(t)
			rigged.must("lock")

			lockPath := filepath.Join(rigged.project, manifest.Directory, lockfile.File)

			written := rigged.read(lockPath)

			forged := forge(written)
			if forged == written {
				t.Fatalf("nothing forged in the lock:\n%s", written)
			}

			if err := os.WriteFile(lockPath, []byte(forged), 0o600); err != nil {
				t.Fatal(err)
			}

			refused := rigged.hermetic(rigged.environ(), "show", "greet")
			if refused.status != cli.ExitFailure || refused.stdout != "" ||
				!strings.Contains(refused.stderr, "invalid lock") {
				t.Errorf("show: %+v; want the lock refused, with nothing shown", refused)
			}

			if said := strings.TrimSuffix(refused.stderr, "\n"); strings.ContainsFunc(said, func(char rune) bool {
				return !unicode.IsGraphic(char)
			}) {
				t.Errorf("show wrote a character that draws nothing: %q", refused.stderr)
			}
		})
	}
}

func TestWhichAndPath(t *testing.T) {
	t.Parallel()

	rigged := newRig(t)
	rigged.must("lock")

	file := strings.TrimSpace(rigged.must("which", "greet"))

	content, err := os.ReadFile(file)
	if err != nil || !bytes.Equal(content, greeting(t)) {
		t.Errorf("which greet names %q, which holds %q, %v", file, content, err)
	}

	tree := strings.TrimSpace(rigged.must("path", "greet"))
	if filepath.Dir(file) != tree {
		t.Errorf("path greet is %q, and which greet is %q, not in it", tree, file)
	}

	type said struct {
		Schema  int    `json:"schema"`
		Name    string `json:"name"`
		Tool    string `json:"tool"`
		Version string `json:"version"`
		Path    string `json:"path"`
	}

	report := decode[said](t, rigged.must("which", "--json", "greet"))
	if report.Path != file || report.Tool != "greet" || report.Version != "v1.0.0" {
		t.Errorf("which --json: %+v", report)
	}

	// A name is the project's in any case, as a typed one is, and is reported
	// as the project writes it.
	if cased := strings.TrimSpace(rigged.must("which", "GREET")); cased != file {
		t.Errorf("which GREET is %q, and which greet is %q", cased, file)
	}

	cased := decode[said](t, rigged.must("which", "--json", "Greet"))
	if cased.Name != "greet" || cased.Tool != "greet" || cased.Path != file {
		t.Errorf("which --json Greet: %+v", cased)
	}

	for _, args := range [][]string{{"which", "absent"}, {"path", "absent"}} {
		ran := rigged.hermetic(rigged.environ(), args...)
		if ran.status != cli.ExitUnknown || ran.stdout != "" || !strings.Contains(ran.stderr, `"absent"`) {
			t.Errorf("hermetic %v: %+v; want a failure naming it", args, ran)
		}
	}

	// A stale project provides nothing.
	rigged.manifest(`version = "v1.0.1"`)

	if stale := rigged.hermetic(rigged.environ(), "which", "greet"); stale.status != cli.ExitStale ||
		!strings.Contains(stale.stderr, "hermetic lock") {
		t.Errorf("which on a stale project: %+v", stale)
	}
}

func TestRoot(t *testing.T) {
	t.Parallel()

	rigged := newRig(t)

	want := "config\t" + rigged.home + "\ndata\t" + rigged.home + "\nstate\t" + rigged.home +
		"\ncache\t" + rigged.home + "\n"

	// It needs no project.
	elsewhere := rigged
	elsewhere.project = t.TempDir()

	if got := elsewhere.must("root"); got != want {
		t.Errorf("root: %q; want %q", got, want)
	}

	report := decode[struct {
		Schema int    `json:"schema"`
		Home   string `json:"home"`
		Config string `json:"config"`
		Data   string `json:"data"`
		State  string `json:"state"`
		Cache  string `json:"cache"`
	}](t, elsewhere.must("root", "--json"))
	if report.Home != rigged.home || report.Data != rigged.home || report.Cache != rigged.home {
		t.Errorf("root --json: %+v", report)
	}
}

func TestHermeticIsANameInTheSealedEnvironment(t *testing.T) {
	t.Parallel()

	rigged := newRig(t)
	rigged.must("lock")

	outside := rigged.child(rigged.environ(), "which", "greet")
	if outside.status != 0 {
		t.Fatalf("which greet: %+v", outside)
	}

	// From another directory, and with nothing of the caller's but what the seal
	// carries: the hermetic it reaches is the one that sealed it, for the same
	// root and project.
	inside := rigged.child(rigged.environ(), slices.Concat([]string{"exec", "--"},
		inShell("cd / && hermetic which greet", `cd \ && hermetic which greet`))...)
	if inside != outside {
		t.Errorf("hermetic which greet under exec: %+v; want %+v", inside, outside)
	}

	offline := rigged.child(rigged.environ(), slices.Concat([]string{"exec", "--offline", "--"},
		inShell("echo $"+root.OfflineVariable, "echo %"+root.OfflineVariable+"%"))...)
	if offline.status != 0 || strings.TrimSpace(offline.stdout) != "1" {
		t.Errorf("exec --offline does not carry offline into the seal: %+v", offline)
	}
}
