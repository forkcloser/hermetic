package cli_test

import (
	"crypto/tls"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/forkcloser/hermetic/internal/cli"
	"github.com/forkcloser/hermetic/internal/manifest"
	"github.com/forkcloser/hermetic/internal/root"
)

// settledHost is a host a project settles for less with, as list --json writes
// it.
type settledHost struct {
	Host       string `json:"host"`
	Protection string `json:"protection"`
	Reason     string `json:"reason"`
}

// A host that has no hybrid key exchange is refused until the project says, of
// that host and by name, what it settles for; what it says is then shown
// wherever a protection given up is.
func TestAHostIsSettledForByName(t *testing.T) {
	t.Parallel()

	rigged := newRigOffering(t, tls.X25519)
	host := strings.TrimPrefix(rigged.publisher.URL, "https://")

	refused := rigged.hermetic(rigged.environ(), "lock")
	if refused.status != cli.ExitNetwork || !strings.Contains(refused.stderr, host+" refused") ||
		!strings.Contains(refused.stderr, `[opt-out.tls-legacy] (whatever the host has): "`+host+`" = "<why>"`) {
		t.Fatalf("lock from a host with no hybrid exchange: %+v; want exit %d, saying what to write",
			refused, cli.ExitNetwork)
	}

	file := filepath.Join(rigged.project, manifest.Directory, manifest.File)
	settle := func(table string) {
		t.Helper()

		written := rigged.manifestText()
		if cut := strings.Index(written, "\n[opt-out."); cut >= 0 {
			written = written[:cut]
		}

		if err := os.WriteFile(file, []byte(written+table), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	// A long curve is not what the host has either.
	settle("\n[opt-out.tls-classical]\n\"" + host + "\" = \"it has nothing better\"\n")

	if still := rigged.hermetic(rigged.environ(), "lock"); still.status != cli.ExitNetwork ||
		!strings.Contains(still.stderr, "[opt-out.tls-legacy]") {
		t.Errorf("lock from a host held to a long curve it has not: %+v", still)
	}

	// Another host settled for is not this one.
	settle("\n[opt-out.tls-legacy]\n\"elsewhere.example.org\" = \"it has nothing better\"\n")

	if other := rigged.hermetic(rigged.environ(), "lock"); other.status != cli.ExitNetwork {
		t.Errorf("lock, another host settled for: %+v", other)
	}

	settle("\n[opt-out.tls-legacy]\n\"" + host + "\" = \"it has nothing better\"\n")
	rigged.must("lock")

	if listed := rigged.must("list"); !strings.HasSuffix(listed, host+"\ta host\tgives up tls-legacy\n") {
		t.Errorf("list: %q; want the host and what is given up with it", listed)
	}

	report := decode[struct {
		Schema    int           `json:"schema"`
		Tools     []listed      `json:"tools"`
		Artifacts []listed      `json:"artifacts"`
		Host      []listedHost  `json:"host"`
		Settles   []settledHost `json:"settles"`
	}](t, rigged.must("list", "--json"))

	if len(report.Settles) != 1 || report.Settles[0].Host != host ||
		report.Settles[0].Protection != manifest.OptOutTLSLegacy || report.Settles[0].Reason != "it has nothing better" {
		t.Errorf("list --json: %+v", report.Settles)
	}

	said := "with " + host + ", gives up tls-legacy: it has nothing better"
	if shown := rigged.hermetic(rigged.environ(), "allow"); !strings.Contains(shown.stdout, said) {
		t.Errorf("allow: %+v; want %q", shown, said)
	}

	gives := rigged.hermetic(rigged.environ(), "verify", "--no-opt-outs")
	if gives.status != cli.ExitUnverified ||
		!strings.Contains(gives.stderr, "with "+host+", the project gives up tls-legacy: it has nothing better") {
		t.Errorf("verify --no-opt-outs: %+v", gives)
	}

	// What is fetched again is fetched the same way.
	if verified := rigged.hermetic(rigged.environ(), "verify"); verified.status != 0 {
		t.Errorf("verify: %+v", verified)
	}

	flagged := rigged.hermetic(
		rigged.environ(),
		"add",
		greetRepository,
		"--opt-out",
		"tls-legacy=it has nothing better",
	)
	if flagged.status != cli.ExitUsage || !strings.Contains(flagged.stderr, "[opt-out.tls-legacy]") {
		t.Errorf("add --opt-out tls-legacy: %+v; want exit %d, saying where it is written", flagged, cli.ExitUsage)
	}
}

// hermetic's forge credential reaches what a project runs only when the
// project asks for it by name.
func TestTheForgeCredentialPassesWhenAskedFor(t *testing.T) {
	t.Parallel()

	rigged := newRig(t)
	rigged.must("lock")

	token := root.GitHubTokenVariable
	caller := rigged.environ(token + "=a-secret")

	if kept := rigged.hermetic(caller, "exec", "--explain"); kept.status != 0 || strings.Contains(kept.stdout, token) {
		t.Errorf("with nothing asked: %+v; want no %s", kept, token)
	}

	file := filepath.Join(rigged.project, manifest.Directory, manifest.File)
	asked := strings.Replace(rigged.manifestText(), `pass-env = ["TOKEN",`, `pass-env = ["`+token+`", "TOKEN",`, 1)

	if err := os.WriteFile(file, []byte(asked), 0o644); err != nil {
		t.Fatal(err)
	}

	passed := rigged.hermetic(caller, "exec", "--explain")
	if want := token + " (value not shown)\tproject (pass-env)\n"; passed.status != 0 ||
		!strings.Contains(passed.stdout, want) || strings.Contains(passed.stdout, "a-secret") {
		t.Errorf("asked for by name: %+v; want %q", passed, want)
	}
}
