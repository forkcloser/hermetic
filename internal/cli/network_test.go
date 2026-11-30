package cli_test

import (
	"bufio"
	"context"
	"crypto/tls"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mycophonic/primordium/filesystem/dirs"

	"github.com/forkcloser/hermetic/internal/cli"
	"github.com/forkcloser/hermetic/internal/projectdir"
)

// asBinary, set in a child's environment, makes the test binary run as the
// binary itself: Main, under the name the dispatch reads from os.Args[0].
const (
	asBinary = "TEST_AS_THE_BINARY"

	// rootDirVar names the binary's root.
	rootDirVar = "HERMETIC_ROOT_DIR"

	// coverDirVar names where a process built with -cover writes its data.
	coverDirVar = "GOCOVERDIR"
)

func TestMain(m *testing.M) {
	if os.Getenv(asBinary) == "1" {
		// Every process built with -cover replaces covmeta.<hash> in its
		// GOCOVERDIR at exit, the file there or not, and two children
		// replacing it at once fail on Windows, on stderr. Each child writes
		// into a directory of its own; asTheBinary collects the counters.
		if shared := os.Getenv(coverDirVar); shared != "" {
			own, err := os.MkdirTemp(shared, "")
			if err != nil {
				panic(err)
			}

			if err := os.Setenv(coverDirVar, own); err != nil {
				panic(err)
			}
		}

		cli.Main(binName, "")

		return
	}

	// A job that runs these tests under a hermetic setup names its own root
	// and manifest in the environment, which a child run as the binary would
	// inherit over the scratch project the test built; the tests set what
	// they need, so the process starts with none of the binary's variables.
	for _, entry := range os.Environ() {
		if name, _, _ := strings.Cut(entry, "="); strings.HasPrefix(name, "HERMETIC_") {
			if err := os.Unsetenv(name); err != nil {
				panic(err)
			}
		}
	}

	// What cli.Main sets before Run, for the tests that run it in-process.
	dirs.SetAppName(binName)

	m.Run()
}

// TestDownloadsRefuseTLS12 holds the library's downloads to the process's
// TLS: a package served over TLS 1.2 only is refused at the handshake. Go's
// default client would complete it and fail later, on the test server's
// untrusted certificate; the refusal is what shows the library ran on the
// replaced client. update-checksum downloads the asset to sum it and fetches
// nothing else, so the run stays on the local server.
func TestDownloadsRefuseTLS12(t *testing.T) {
	t.Parallel()

	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, "never served")
	}))
	server.TLS = &tls.Config{
		MaxVersion: tls.VersionTLS12,
	}
	server.StartTLS()
	t.Cleanup(server.Close)

	binary := binaryNamed(t)

	root := t.TempDir()
	write(
		t,
		filepath.Join(root, "policy.yaml"),
		"registries:\n  - type: standard\n    ref: semver(\">= 3.0.0\")\npackages:\n  - registry: standard\n",
	)

	project := t.TempDir()
	write(
		t,
		filepath.Join(project, projectdir.Dir, projectdir.Config),
		"checksum:\n  enabled: true\nregistries:\n  - name: local\n    type: local\n    path: registry.yaml\npackages:\n  - name: probe/probe@v1.0.0\n    registry: local\n",
	)
	write(
		t,
		filepath.Join(project, projectdir.Dir, "registry.yaml"),
		"packages:\n  - type: http\n    repo_owner: probe\n    repo_name: probe\n    url: "+server.URL+"/probe-{{.Version}}.tar.gz\n    format: tar.gz\n",
	)
	write(t, filepath.Join(project, projectdir.Dir, projectdir.Policy),
		"registries:\n  - name: local\n    type: local\n    path: registry.yaml\npackages:\n  - registry: local\n")

	env := asTheBinary(t, rootDirVar+"="+root)

	allow := exec.CommandContext(
		t.Context(),
		binary,
		"policy",
		"allow",
		filepath.Join(projectdir.Dir, projectdir.Policy),
	)

	allow.Dir, allow.Env = project, env
	if out, err := allow.CombinedOutput(); err != nil {
		t.Fatalf("policy allow: %v\n%s", err, out)
	}

	// The library retries a failed download with its own backoff; the first
	// refusal is the verdict, so the child is stopped there.
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()

	run := exec.CommandContext(ctx, binary, "update-checksum")
	run.Dir, run.Env = project, env

	stderr, err := run.StderrPipe()
	if err != nil {
		t.Fatal(err)
	}

	if err := run.Start(); err != nil {
		t.Fatal(err)
	}

	var seen []string

	refused := false

	for lines := bufio.NewScanner(stderr); lines.Scan(); {
		line := lines.Text()
		seen = append(seen, line)

		if strings.Contains(line, "x509:") {
			break
		}

		if strings.Contains(line, "protocol version not supported") {
			refused = true

			break
		}
	}

	cancel()

	_ = run.Wait()

	if !refused {
		t.Fatalf(
			"update-checksum against a TLS 1.2 server: want the handshake refused, got\n%s",
			strings.Join(seen, "\n"),
		)
	}
}

// asTheBinary is the environment that runs the test binary as the binary:
// this process's, with extra after it. Under coverage, the children's
// GOCOVERDIR is a directory of this test's, each child writing into its own
// directory below it, and the counter files they leave are copied into this
// process's GOCOVERDIR when the test ends, where the coverage report reads
// them. A child run without it still writes its own directory, but below
// the shared one, where the report never looks.
func asTheBinary(t *testing.T, extra ...string) []string {
	t.Helper()

	env := append(slices.DeleteFunc(os.Environ(), func(entry string) bool {
		return strings.HasPrefix(entry, coverDirVar+"=")
	}), asBinary+"=1")

	shared := os.Getenv(coverDirVar)
	if shared == "" {
		return append(env, extra...)
	}

	staged := t.TempDir()

	t.Cleanup(func() {
		err := filepath.WalkDir(staged, func(path string, entry fs.DirEntry, err error) error {
			if err != nil || entry.IsDir() || !strings.HasPrefix(entry.Name(), "covcounters.") {
				return err
			}

			return copyNew(path, filepath.Join(shared, entry.Name()))
		})
		if err != nil {
			t.Errorf("collect the children's coverage counters: %v", err)
		}
	})

	return append(append(env, coverDirVar+"="+staged), extra...)
}

// copyNew copies the file at from to a new file at to.
func copyNew(from, to string) error {
	content, err := os.ReadFile(from)
	if err != nil {
		return err
	}

	file, err := os.OpenFile(to, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}

	if _, err := file.Write(content); err != nil {
		_ = file.Close()

		return err
	}

	return file.Close()
}

// binaryNamed links the test binary under the binary's own name, which the
// dispatch requires: any other name is a tool to run.
func binaryNamed(t *testing.T) string {
	t.Helper()

	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}

	name := binName
	if runtime.GOOS == "windows" {
		name += ".exe"
	}

	link := filepath.Join(t.TempDir(), name)
	if err := os.Link(self, link); err != nil {
		t.Fatalf("link the test binary as %s: %v", name, err)
	}

	return link
}

func write(t *testing.T, path, content string) {
	t.Helper()

	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}
