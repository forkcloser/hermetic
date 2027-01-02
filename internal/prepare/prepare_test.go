package prepare_test

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sync"
	"testing"
	"time"
	"unicode/utf16"

	"github.com/forkcloser/hermetic/internal/digest"
	"github.com/forkcloser/hermetic/internal/fetch"
	"github.com/forkcloser/hermetic/internal/index"
	"github.com/forkcloser/hermetic/internal/lockfile"
	"github.com/forkcloser/hermetic/internal/manifest"
	"github.com/forkcloser/hermetic/internal/platform"
	"github.com/forkcloser/hermetic/internal/prepare"
	"github.com/forkcloser/hermetic/internal/project"
	"github.com/forkcloser/hermetic/internal/releasetest"
	"github.com/forkcloser/hermetic/internal/resolve"
	"github.com/forkcloser/hermetic/internal/root"
	"github.com/forkcloser/hermetic/internal/store"
	"github.com/forkcloser/hermetic/internal/store/storetest"
)

const (
	fmtAsset   = "/fmt/v1.4.2/fmt_linux_amd64.tar.gz"
	queryAsset = "/query/v0.9.0/query-linux-amd64"
)

// rig is a publisher, a project locked against it, and a preparer whose store
// holds nothing yet.
type rig struct {
	publisher *releasetest.Server
	project   project.Project
	lock      lockfile.Lock
	preparer  prepare.Preparer
	linux     platform.Platform
}

func newRig(t *testing.T) rig {
	t.Helper()

	publisher := releasetest.Serve(t, map[string][]byte{
		fmtAsset: releasetest.TarGz(t,
			releasetest.File{Name: "fmt/bin/fmt", Body: "fmt for linux", Executable: true}),
		queryAsset: []byte("query for linux"),
	})

	dir := t.TempDir()
	content := `
schema = 1
cooldown = { default = "0" }
platforms = ["linux/amd64"]

[tools.fmt]
source = "` + publisher.URL + `/fmt/{version}/fmt_{os}_{arch}.tar.gz"
version = "v1.4.2"
unpack = "tar.gz"
provides = { fmt = "fmt/bin/fmt" }
opt-out.authenticity = "not signed"

[tools.query]
source = "` + publisher.URL + `/query/{version}/query-{os}-{arch}"
version = "v0.9.0"
unpack = "none"
provides = { query = "query-{os}-{arch}" }
opt-out.authenticity = "not signed"
`

	if err := errors.Join(
		os.Mkdir(filepath.Join(dir, manifest.Directory), 0o755),
		os.WriteFile(filepath.Join(dir, manifest.Directory, manifest.File), []byte(content), 0o644),
	); err != nil {
		t.Fatal(err)
	}

	found, err := project.Find(dir, "")
	if err != nil {
		t.Fatal(err)
	}

	client := newFetch(t, fetch.Options{Roots: publisher.Roots})

	// The lock is resolved into a store of its own: the preparer's starts empty,
	// as on a machine that only has the committed files.
	lock, err := resolve.Resolver{Store: openStore(t), Fetch: client, Report: func(string) {}}.
		Lock(t.Context(), found.Manifest, lockfile.Lock{}, resolve.Allowed{})
	if err != nil {
		t.Fatal(err)
	}

	home := t.TempDir()
	storetest.Writable(t, home)

	settings, err := root.Read([]string{root.HomeVariable + "=" + home}, nil)
	if err != nil {
		t.Fatal(err)
	}

	held, err := store.Open(store.Places{
		Trees: settings.Root.Store(), Blobs: settings.Root.Downloads(),
	}, store.Limits{})
	if err != nil {
		t.Fatal(err)
	}

	linux, err := platform.Parse("linux/amd64")
	if err != nil {
		t.Fatal(err)
	}

	// What a name is made of when it is not a link to its tool: here any file
	// does, since no test runs it.
	launcher := filepath.Join(t.TempDir(), "hermetic-launch")
	if err := os.WriteFile(launcher, []byte(launched), 0o755); err != nil {
		t.Fatal(err)
	}

	return rig{
		publisher: publisher, project: found, lock: lock, linux: linux,
		preparer: prepare.Preparer{
			Root: settings.Root, Store: held, Fetch: client, Report: func(string) {}, Launcher: launcher,
		},
	}
}

const launched = "the launcher"

// named is what a name of a tools directory holds, read through it: its tool's
// file where the name is a link to it, and the launcher's where it is not, as
// every name is on Windows.
func named(t *testing.T, tools, name string) string {
	t.Helper()

	if runtime.GOOS == "windows" {
		name += ".exe"
	}

	read, err := os.ReadFile(filepath.Join(tools, name))
	if err != nil {
		t.Fatal(err)
	}

	return string(read)
}

// recorded is the file a tools directory records for a name.
func recorded(t *testing.T, tools, name string) string {
	t.Helper()

	record, err := index.ReadTools(filepath.Join(filepath.Dir(tools), index.ToolsFile))
	if err != nil {
		t.Fatal(err)
	}

	return record.Names[name].File
}

// followed is the file a program of the MSYS runtime reaches by a name of a
// tools directory on Windows: the target of the link beside the launcher, in
// the runtime's own format.
func followed(t *testing.T, tools, name string) string {
	t.Helper()

	read, err := os.ReadFile(filepath.Join(tools, name))
	if err != nil {
		t.Fatal(err)
	}

	target, linked := bytes.CutPrefix(read, []byte("!<symlink>\xff\xfe"))
	if !linked || len(target)%2 != 0 {
		t.Fatalf("%s is no link of the MSYS runtime: %q", name, read)
	}

	units := make([]uint16, len(target)/2)
	for unit := range units {
		units[unit] = binary.LittleEndian.Uint16(target[2*unit:])
	}

	if len(units) == 0 || units[len(units)-1] != 0 {
		t.Fatalf("the link %s does not end its target: %q", name, read)
	}

	return string(utf16.Decode(units[:len(units)-1]))
}

func openStore(t *testing.T) *store.Store {
	t.Helper()

	base := t.TempDir()
	storetest.Writable(t, base)

	held, err := store.Open(store.Places{
		Trees: filepath.Join(
			base,
			"store",
		),
		Blobs: filepath.Join(base, "store"),
	}, store.Limits{})
	if err != nil {
		t.Fatal(err)
	}

	return held
}

// A program on Windows that starts a tool by a path of 260 characters fails.
// The tools directory is env/<record>/bin under its root, with the record's
// whole digest.
func TestTheToolsDirectoryLeavesAPathRoomForItsRootAndAFile(t *testing.T) {
	t.Parallel()

	rigged := newRig(t)

	tools, err := rigged.preparer.Tools(t.Context(), rigged.project, rigged.lock, rigged.linux)
	if err != nil {
		t.Fatal(err)
	}

	// From the root itself: a directory found by walking up from the tools
	// directory is under it wherever the tools directory is.
	home := rigged.preparer.Root.State()
	record := filepath.Base(filepath.Dir(tools))

	if tools != filepath.Join(home, "env", record, "bin") ||
		!regexp.MustCompile(`^[0-9a-f]{64}$`).MatchString(record) {
		t.Errorf("the tools directory is %s; want env/<a digest>/bin under %s", tools, home)
	}

	// A root of a hundred characters and a file's name of eighty fit with it.
	const most = 73

	if past := len(tools) - len(home); past > most {
		t.Errorf("the tools directory is %d characters past its root; want %d at most", past, most)
	}
}

// A tools directory is its root's, and the working trees whose record is the
// same have the same one. A tool fetched when its name is first called is
// fetched under what the directory records as given up: a project must never
// be handed the directory of one that gave up more.
func TestWorkingTreesHaveOneToolsDirectoryOnlyForOneRecord(t *testing.T) {
	t.Parallel()

	rigged := newRig(t)

	tools, err := rigged.preparer.Tools(t.Context(), rigged.project, rigged.lock, rigged.linux)
	if err != nil {
		t.Fatal(err)
	}

	elsewhere := rigged.project
	elsewhere.Dir = t.TempDir()

	again, err := rigged.preparer.Tools(t.Context(), elsewhere, rigged.lock, rigged.linux)
	if err != nil {
		t.Fatal(err)
	}

	if again != tools {
		t.Errorf("the same lock in another working tree is prepared in %s; want %s", again, tools)
	}

	laxer := elsewhere
	laxer.Manifest.Hosts = map[string]manifest.Host{
		"old.example.org": {GivesUp: manifest.OptOutTLSLegacy, Why: "it has nothing better"},
	}

	other, err := rigged.preparer.Tools(t.Context(), laxer, rigged.lock, rigged.linux)
	if err != nil {
		t.Fatal(err)
	}

	if other == tools {
		t.Errorf("a project that gives up more has the directory of one that does not: %s", other)
	}

	record, err := index.ReadTools(filepath.Join(filepath.Dir(tools), index.ToolsFile))
	if err != nil {
		t.Fatal(err)
	}

	if len(record.GivesUp) != 0 {
		t.Errorf("the directory of a project that gives up nothing records %v as given up", record.GivesUp)
	}
}

func TestTools(t *testing.T) {
	t.Parallel()

	rigged := newRig(t)

	tools, err := rigged.preparer.Tools(t.Context(), rigged.project, rigged.lock, rigged.linux)
	if err != nil {
		t.Fatal(err)
	}

	for name, want := range map[string]string{"fmt": "fmt for linux", "query": "query for linux"} {
		if read, readErr := os.ReadFile(recorded(t, tools, name)); readErr != nil || string(read) != want {
			t.Errorf("the file recorded for %s holds %q, %v; want %q", name, read, readErr, want)
		}

		// A link to the tool, but on Windows, where a name is the launcher.
		if runtime.GOOS == "windows" {
			want = launched
		}

		if got := named(t, tools, name); got != want {
			t.Errorf("%s holds %q; want %q", name, got, want)
		}
	}

	// On Windows each name has, beside the launcher, the link a program of the
	// MSYS runtime follows to the tool's file.
	entries := 2

	if runtime.GOOS == "windows" {
		entries = 4

		for _, name := range []string{"fmt", "query"} {
			if got, want := followed(t, tools, name), recorded(t, tools, name); got != want {
				t.Errorf("the link beside %s leads to %q; want %q", name, got, want)
			}
		}
	}

	if items, listErr := os.ReadDir(tools); listErr != nil || len(items) != entries {
		t.Errorf("the tools directory holds %d entries, %v; want %d", len(items), listErr, entries)
	}

	again, err := rigged.preparer.Tools(t.Context(), rigged.project, rigged.lock, rigged.linux)
	if err != nil || again != tools {
		t.Errorf("prepared again: %q, %v; want the same directory", again, err)
	}

	// Once for the lock, once for the preparer's own store, and never again.
	for _, path := range []string{fmtAsset, queryAsset} {
		if got := rigged.publisher.Requests(path); got != 2 {
			t.Errorf("%s was fetched %d times, want 2", path, got)
		}
	}
}

// On Windows a command about to run holds every tool: a program of the MSYS
// runtime reaches a name's file by the link beside the launcher, which is
// there only for a tool the store holds.
func TestEnvironmentOnWindowsHoldsEveryTool(t *testing.T) {
	t.Parallel()

	if runtime.GOOS != "windows" {
		t.Skip("elsewhere a tool is fetched when its name is first called")
	}

	rigged := newRig(t)

	tools, err := rigged.preparer.Environment(t.Context(), rigged.project, rigged.lock, rigged.linux, nil)
	if err != nil {
		t.Fatal(err)
	}

	for name, path := range map[string]string{"fmt": fmtAsset, "query": queryAsset} {
		// Once for the lock, and once for the directory.
		if got := rigged.publisher.Requests(path); got != 2 {
			t.Errorf("%s was fetched %d times, want 2", path, got)
		}

		if got, want := followed(t, tools, name), recorded(t, tools, name); got != want {
			t.Errorf("the link beside %s leads to %q; want %q", name, got, want)
		}
	}
}

// A command about to run fetches nothing its variables do not refer to: a name
// is the launcher's until it is called, and its tool's once that was fetched.
func TestEnvironmentFetchesAToolWhenItsNameIsCalled(t *testing.T) {
	t.Parallel()

	if runtime.GOOS == "windows" {
		t.Skip("on Windows a command holds every tool before it runs")
	}

	rigged := newRig(t)

	tools, err := rigged.preparer.Environment(t.Context(), rigged.project, rigged.lock, rigged.linux, nil)
	if err != nil {
		t.Fatal(err)
	}

	for _, name := range []string{"fmt", "query"} {
		if got := named(t, tools, name); got != launched {
			t.Errorf("before any call, %s holds %q; want the launcher", name, got)
		}
	}

	// Once for the lock, and not for the directory.
	for _, path := range []string{fmtAsset, queryAsset} {
		if got := rigged.publisher.Requests(path); got != 1 {
			t.Errorf("%s was fetched %d times, want 1", path, got)
		}
	}

	file, err := rigged.preparer.Held(t.Context(), tools, "fmt")
	if err != nil {
		t.Fatal(err)
	}

	if read, readErr := os.ReadFile(
		file,
	); readErr != nil || string(read) != "fmt for linux" ||
		file != recorded(t, tools, "fmt") {
		t.Errorf("fmt, once called, is %s, which holds %q, %v", file, read, readErr)
	}

	if fetched, spared := rigged.publisher.Requests(fmtAsset), rigged.publisher.Requests(queryAsset); fetched != 2 ||
		spared != 1 {
		t.Errorf("after fmt was called, fmt was fetched %d times and query %d; want 2 and 1", fetched, spared)
	}

	if runtime.GOOS != "windows" {
		if got := named(t, tools, "fmt"); got != "fmt for linux" {
			t.Errorf("after its call, fmt holds %q; want its tool", got)
		}
	}

	if got := named(t, tools, "query"); got != launched {
		t.Errorf("after the call of fmt, query holds %q; want the launcher still", got)
	}

	if _, err = rigged.preparer.Held(t.Context(), tools, "absent"); !errors.Is(err, prepare.ErrEnvironment) {
		t.Errorf("Held of a name the directory has not: %v; want ErrEnvironment", err)
	}

	// Every tool held is the same directory, with no name left to the launcher.
	whole, err := rigged.preparer.Tools(t.Context(), rigged.project, rigged.lock, rigged.linux)
	if err != nil || whole != tools {
		t.Fatalf("Tools = %q, %v; want %q", whole, err, tools)
	}

	if runtime.GOOS != "windows" {
		if got := named(t, tools, "query"); got != "query for linux" {
			t.Errorf("with every tool held, query holds %q; want its tool", got)
		}
	}
}

// A name whose tool a prune took is fetched again when it is called, and the
// directory is then as the store is: the name called has its tool, and the
// other, whose tool is gone still, is the launcher and nothing else.
func TestANameIsFetchedAgainAfterAPrune(t *testing.T) {
	t.Parallel()

	rigged := newRig(t)

	tools, err := rigged.preparer.Tools(t.Context(), rigged.project, rigged.lock, rigged.linux)
	if err != nil {
		t.Fatal(err)
	}

	removed, err := rigged.preparer.Store.Prune(t.Context(), nil, time.Now().Add(time.Hour), false)
	if err != nil || removed.Trees != 2 {
		t.Fatalf("Prune = %+v, %v; want the two trees removed", removed, err)
	}

	file, err := rigged.preparer.Held(t.Context(), tools, "fmt")
	if err != nil {
		t.Fatal(err)
	}

	if read, readErr := os.ReadFile(
		file,
	); readErr != nil || string(read) != "fmt for linux" ||
		file != recorded(t, tools, "fmt") {
		t.Errorf("fmt, called after the prune, is %s, which holds %q, %v", file, read, readErr)
	}

	// Once for the lock, once for the directory, and once more for fmt alone.
	if fetched, spared := rigged.publisher.Requests(fmtAsset), rigged.publisher.Requests(queryAsset); fetched != 3 ||
		spared != 2 {
		t.Errorf("after fmt was called, fmt was fetched %d times and query %d; want 3 and 2", fetched, spared)
	}

	if got := named(t, tools, "query"); got != launched {
		t.Errorf("query, whose tool is gone, holds %q; want the launcher", got)
	}

	if runtime.GOOS != "windows" {
		if got := named(t, tools, "fmt"); got != "fmt for linux" {
			t.Errorf("after its call, fmt holds %q; want its tool", got)
		}

		return
	}

	// On Windows the link of the MSYS runtime follows the tool: back beside
	// fmt, and gone from beside query, where it would lead nowhere and hide
	// the launcher.
	if got, want := followed(t, tools, "fmt"), recorded(t, tools, "fmt"); got != want {
		t.Errorf("the link beside fmt leads to %q; want %q", got, want)
	}

	if _, err = os.Lstat(filepath.Join(tools, "query")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the link beside query, whose tool is gone: %v; want none", err)
	}
}

func TestToolsPreparedAtOnceFetchEachFileOnce(t *testing.T) {
	t.Parallel()

	rigged := newRig(t)

	var callers sync.WaitGroup

	failures := make(chan error, 6)

	for range cap(failures) {
		callers.Go(func() {
			if _, err := rigged.preparer.Tools(t.Context(), rigged.project, rigged.lock, rigged.linux); err != nil {
				failures <- err
			}
		})
	}

	callers.Wait()
	close(failures)

	for err := range failures {
		t.Error(err)
	}

	// Once for the lock, and once for all the callers together.
	for _, path := range []string{fmtAsset, queryAsset} {
		if got := rigged.publisher.Requests(path); got != 2 {
			t.Errorf("%s was fetched %d times, want 2", path, got)
		}
	}
}

func TestToolsOffline(t *testing.T) {
	t.Parallel()

	rigged := newRig(t)
	online := rigged.preparer.Fetch
	rigged.preparer.Fetch = newFetch(t, fetch.Options{Offline: true})

	if _, err := rigged.preparer.Tools(
		t.Context(),
		rigged.project,
		rigged.lock,
		rigged.linux,
	); !errors.Is(
		err,
		fetch.ErrOffline,
	) {
		t.Fatalf("offline, with an empty store: Tools = %v, want ErrOffline", err)
	}

	rigged.preparer.Fetch = online

	if _, err := rigged.preparer.Tools(t.Context(), rigged.project, rigged.lock, rigged.linux); err != nil {
		t.Fatal(err)
	}

	rigged.preparer.Fetch = newFetch(t, fetch.Options{Offline: true})

	if _, err := rigged.preparer.Tools(t.Context(), rigged.project, rigged.lock, rigged.linux); err != nil {
		t.Errorf("offline, with the store filled: Tools = %v", err)
	}
}

// A download the store holds is not trusted: one that is not what its name says
// is removed and fetched again, and the tool is made of what was fetched.
func TestAHeldDownloadThatIsNotItsNameIsFetchedAgain(t *testing.T) {
	t.Parallel()

	rigged := newRig(t)

	if _, err := rigged.preparer.Tools(t.Context(), rigged.project, rigged.lock, rigged.linux); err != nil {
		t.Fatal(err)
	}

	keep := map[digest.Digest]bool{}
	for _, tool := range rigged.lock.Tools {
		keep[tool.Assets[rigged.linux].Digest] = true
	}

	removed, err := rigged.preparer.Store.Prune(t.Context(), keep, time.Now().Add(time.Hour), false)
	if err != nil || removed.Trees != 2 || removed.Blobs != 0 {
		t.Fatalf("Prune = %+v, %v; want the two trees removed and both downloads kept", removed, err)
	}

	asset := rigged.lock.Tools["query"].Assets[rigged.linux]

	download, held, err := rigged.preparer.Store.Blob(asset.Digest)
	if err != nil || !held {
		t.Fatalf("Blob = %q, %v, %v; want the download held", download, held, err)
	}

	if replaced := errors.Join(
		os.Chmod(download, 0o644),
		os.WriteFile(download, []byte("something else"), 0o644),
	); replaced != nil {
		t.Fatal(replaced)
	}

	tools, err := rigged.preparer.Tools(t.Context(), rigged.project, rigged.lock, rigged.linux)
	if err != nil {
		t.Fatalf("Tools, a download replaced in the store: %v", err)
	}

	if read, readErr := os.ReadFile(recorded(t, tools, "query")); readErr != nil || string(read) != "query for linux" {
		t.Errorf("query is %q, %v; want what its publisher serves", read, readErr)
	}

	if read, readErr := os.ReadFile(download); readErr != nil || string(read) != "query for linux" {
		t.Errorf("the download is %q, %v; want what its name says", read, readErr)
	}

	// With no network, the same download is not replaced, and nothing is made of it.
	removed, err = rigged.preparer.Store.Prune(t.Context(), keep, time.Now().Add(time.Hour), false)
	if err != nil || removed.Trees != 2 {
		t.Fatalf("Prune = %+v, %v; want the two trees removed", removed, err)
	}

	if replaced := errors.Join(
		os.Chmod(download, 0o644),
		os.WriteFile(download, []byte("something else"), 0o644),
	); replaced != nil {
		t.Fatal(replaced)
	}

	rigged.preparer.Fetch = newFetch(t, fetch.Options{Offline: true})

	if _, err := rigged.preparer.Tools(
		t.Context(), rigged.project, rigged.lock, rigged.linux,
	); !errors.Is(err, fetch.ErrOffline) {
		t.Errorf("offline, a download replaced in the store: Tools = %v, want ErrOffline", err)
	}

	if _, held, err := rigged.preparer.Store.Blob(asset.Digest); err != nil || held {
		t.Errorf("the replaced download is still held (%v, %v)", held, err)
	}
}

func TestToolsRefuses(t *testing.T) {
	t.Parallel()

	for title, test := range map[string]struct {
		change func(t *testing.T, rigged *rig)
		want   error
	}{
		"a file replaced since it was locked": {func(t *testing.T, rigged *rig) {
			t.Helper()
			rigged.publisher.Set(queryAsset, []byte("query, replaced"))
		}, store.ErrMismatch},
		"a file replaced by one as long": {func(t *testing.T, rigged *rig) {
			t.Helper()
			rigged.publisher.Set(queryAsset, []byte("QUERY FOR LINUX"))
		}, store.ErrMismatch},
		"a file no longer published": {func(t *testing.T, rigged *rig) {
			t.Helper()
			rigged.publisher.Set(fmtAsset, nil)
		}, fetch.ErrStatus},
		"a platform the manifest does not list": {func(t *testing.T, rigged *rig) {
			t.Helper()

			other, err := platform.Parse("darwin/arm64")
			if err != nil {
				t.Fatal(err)
			}

			rigged.linux = other
		}, prepare.ErrPlatform},
		"a name two tools provide": {func(t *testing.T, rigged *rig) {
			t.Helper()

			asset := rigged.lock.Tools["query"].Assets[rigged.linux]
			asset.Provides = map[string]string{"fmt": "query-linux-amd64"}
			rigged.lock.Tools["query"].Assets[rigged.linux] = asset
		}, prepare.ErrConflict},
		"a tool that provides hermetic's own name": {func(t *testing.T, rigged *rig) {
			t.Helper()

			asset := rigged.lock.Tools["query"].Assets[rigged.linux]
			asset.Provides = map[string]string{"hermetic": "query-linux-amd64"}
			rigged.lock.Tools["query"].Assets[rigged.linux] = asset
		}, prepare.ErrConflict},
		"two names that differ by case alone": {func(t *testing.T, rigged *rig) {
			t.Helper()

			asset := rigged.lock.Tools["query"].Assets[rigged.linux]
			asset.Provides = map[string]string{"Fmt": "query-linux-amd64"}
			rigged.lock.Tools["query"].Assets[rigged.linux] = asset
		}, prepare.ErrConflict},
	} {
		t.Run(title, func(t *testing.T) {
			t.Parallel()

			rigged := newRig(t)
			test.change(t, &rigged)

			tools, err := rigged.preparer.Tools(t.Context(), rigged.project, rigged.lock, rigged.linux)
			if !errors.Is(err, test.want) {
				t.Errorf("Tools = %q, %v; want %v", tools, err, test.want)
			}
		})
	}
}

// newFetch is a client, or the end of the test.
func newFetch(t *testing.T, options fetch.Options) *fetch.Client {
	t.Helper()

	client, err := fetch.New(options)
	if err != nil {
		t.Fatal(err)
	}

	return client
}

// A pruning decides from the records of use, then removes. A project prepared
// between the two records its use once the pruning is over, and looks for its
// trees in what the pruning left: it is never told of a tree the pruning then
// takes.
func TestAProjectPreparedDuringAPruningRecordsItsUseAfterIt(t *testing.T) {
	t.Parallel()

	rigged := newRig(t)

	if _, err := rigged.preparer.Tools(t.Context(), rigged.project, rigged.lock, rigged.linux); err != nil {
		t.Fatal(err)
	}

	// A window nothing was prepared in: the pruning spares no tree.
	later := time.Now().Add(time.Hour)

	used, done, err := prepare.Used(t.Context(), rigged.preparer.Root, later)
	if err != nil || len(used) != 0 {
		t.Fatalf("Used = %v, %v; want nothing used", used, err)
	}

	waiting, stop := context.WithTimeout(t.Context(), 200*time.Millisecond)
	defer stop()

	if _, err = rigged.preparer.Tools(
		waiting, rigged.project, rigged.lock, rigged.linux,
	); !errors.Is(err, context.DeadlineExceeded) {
		done()
		t.Fatalf("Tools, while a pruning holds the records of use: %v; want it to wait for the pruning", err)
	}

	removed, err := rigged.preparer.Store.Prune(t.Context(), used, later, false)

	done()

	if err != nil || removed.Trees != 2 {
		t.Fatalf("Prune = %+v, %v; want the two trees removed", removed, err)
	}

	tools, err := rigged.preparer.Tools(t.Context(), rigged.project, rigged.lock, rigged.linux)
	if err != nil {
		t.Fatal(err)
	}

	if read, readErr := os.ReadFile(recorded(t, tools, "query")); readErr != nil || string(read) != "query for linux" {
		t.Errorf("query, prepared after the pruning, is %q, %v; want its tool", read, readErr)
	}

	// What it recorded is what the next pruning spares.
	spared, release, err := prepare.Used(t.Context(), rigged.preparer.Root, time.Now().Add(-time.Hour))
	if err != nil || len(spared) != 2 {
		t.Fatalf("Used, after the project was prepared = %v, %v; want its two trees", spared, err)
	}

	release()
}
