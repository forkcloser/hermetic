package resolve_test

import (
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/forkcloser/hermetic/internal/digest"
	"github.com/forkcloser/hermetic/internal/fetch"
	"github.com/forkcloser/hermetic/internal/lockfile"
	"github.com/forkcloser/hermetic/internal/machine/machinetest"
	"github.com/forkcloser/hermetic/internal/manifest"
	"github.com/forkcloser/hermetic/internal/platform"
	"github.com/forkcloser/hermetic/internal/releasetest"
	"github.com/forkcloser/hermetic/internal/resolve"
	"github.com/forkcloser/hermetic/internal/store"
	"github.com/forkcloser/hermetic/internal/store/storetest"
)

// rig is a publisher, a store, and a resolver between them.
type rig struct {
	publisher *releasetest.Server
	store     *store.Store
	resolver  resolve.Resolver
	reported  *[]string
}

func newRig(t *testing.T) rig {
	t.Helper()

	publisher := releasetest.Serve(t, map[string][]byte{
		"/fmt/v1.4.2/fmt_linux_amd64.tar.gz": releasetest.TarGz(t,
			releasetest.File{Name: "fmt/bin/fmt", Body: "fmt for linux", Executable: true},
			releasetest.File{Name: "fmt/README", Body: "read me"}),
		"/fmt/v1.4.2/fmt_macOS_arm64.tar.gz": releasetest.TarGz(t,
			releasetest.File{Name: "fmt/bin/fmt", Body: "fmt for macOS", Executable: true}),
		"/query/v0.9.0/query-linux-amd64":  []byte("query for linux"),
		"/query/v0.9.0/query-darwin-arm64": []byte("query for macOS"),
		"/fmt/v1.4.3/fmt_linux_amd64.tar.gz": releasetest.TarGz(t,
			releasetest.File{Name: "fmt/bin/fmt", Body: "fmt for linux, newer", Executable: true}),
		"/fmt/v1.4.3/fmt_macOS_arm64.tar.gz": releasetest.TarGz(t,
			releasetest.File{Name: "fmt/bin/fmt", Body: "fmt for macOS, newer", Executable: true}),
	})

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

	var reported []string

	return rig{
		publisher: publisher,
		store:     held,
		reported:  &reported,
		resolver: resolve.Resolver{
			Store:  held,
			Fetch:  newFetch(t, fetch.Options{Roots: publisher.Roots}),
			Report: func(line string) { reported = append(reported, line) },
		},
	}
}

// manifestFor is a manifest of two tools served by the rig's publisher.
func (r rig) manifestFor(t *testing.T, edits ...string) manifest.Manifest {
	t.Helper()

	content := `
schema = 1
cooldown = { default = "0" }
platforms = ["darwin/arm64", "linux/amd64"]

[tools.fmt]
source = "` + r.publisher.URL + `/fmt/{version}/fmt_{os}_{arch}.tar.gz"
version = "v1.4.2"
unpack = "tar.gz"
provides = { fmt = "fmt/bin/fmt" }
names.os = { darwin = "macOS" }
opt-out.authenticity = "not signed"

[tools.query]
source = "` + r.publisher.URL + `/query/{version}/query-{os}-{arch}"
version = "v0.9.0"
unpack = "none"
provides = { query = "query-{os}-{arch}" }
opt-out.authenticity = "not signed"
`

	for index := 0; index+1 < len(edits); index += 2 {
		if !strings.Contains(content, edits[index]) {
			t.Fatalf("the manifest does not hold %q", edits[index])
		}

		content = strings.Replace(content, edits[index], edits[index+1], 1)
	}

	parsed, err := manifest.Parse([]byte(content))
	if err != nil {
		t.Fatal(err)
	}

	return parsed
}

func platformNamed(t *testing.T, name string) platform.Platform {
	t.Helper()

	parsed, err := platform.Parse(name)
	if err != nil {
		t.Fatal(err)
	}

	return parsed
}

func TestLock(t *testing.T) {
	t.Parallel()

	rigged := newRig(t)
	from := rigged.manifestFor(t)

	lock, err := rigged.resolver.Lock(t.Context(), from, lockfile.Lock{}, resolve.Allowed{})
	if err != nil {
		t.Fatal(err)
	}

	if stale := lock.Check(from); stale != nil {
		t.Errorf("the lock just resolved is stale: %v", stale)
	}

	linux := lock.Tools["query"].Assets[platformNamed(t, "linux/amd64")]

	want := lockfile.Asset{
		URL:      rigged.publisher.URL + "/query/v0.9.0/query-linux-amd64",
		Digest:   digest.Of([]byte("query for linux")),
		Size:     int64(len("query for linux")),
		Unpack:   store.FormatNone,
		Provides: map[string]string{"query": "query-linux-amd64"},
	}

	if linux.URL != want.URL || linux.Digest != want.Digest || linux.Size != want.Size || linux.Unpack != want.Unpack ||
		linux.Provides["query"] != "query-linux-amd64" {
		t.Errorf("query for linux/amd64 is locked as %+v, want %+v", linux, want)
	}

	for name, tool := range lock.Tools {
		for target, asset := range tool.Assets {
			for provided, where := range asset.Provides {
				if _, err := rigged.store.Executable(asset.Tree(), where); err != nil {
					t.Errorf("%s (%s): %s: %v", name, target, provided, err)
				}
			}
		}
	}

	if len(*rigged.reported) != 4 || !strings.Contains((*rigged.reported)[0], "fmt v1.4.2 (darwin/arm64)") {
		t.Errorf("reported %q, want one line per tool and platform", *rigged.reported)
	}
}

func TestLockKeepsWhatIsStillResolved(t *testing.T) {
	t.Parallel()

	rigged := newRig(t)

	first, err := rigged.resolver.Lock(t.Context(), rigged.manifestFor(t), lockfile.Lock{}, resolve.Allowed{})
	if err != nil {
		t.Fatal(err)
	}

	bumped := rigged.manifestFor(t, `version = "v1.4.2"`, `version = "v1.4.3"`)

	second, err := rigged.resolver.Lock(t.Context(), bumped, first, resolve.Allowed{})
	if err != nil {
		t.Fatal(err)
	}

	if stale := second.Check(bumped); stale != nil {
		t.Errorf("the lock resolved again is stale: %v", stale)
	}

	if second.Tools["fmt"].Version != "v1.4.3" {
		t.Errorf("fmt is locked at %s, want v1.4.3", second.Tools["fmt"].Version)
	}

	for path, want := range map[string]int{
		"/query/v0.9.0/query-linux-amd64":    1,
		"/fmt/v1.4.2/fmt_linux_amd64.tar.gz": 1,
		"/fmt/v1.4.3/fmt_linux_amd64.tar.gz": 1,
	} {
		if got := rigged.publisher.Requests(path); got != want {
			t.Errorf("%s was fetched %d times, want %d", path, got, want)
		}
	}

	fewer := rigged.manifestFor(t, `platforms = ["darwin/arm64", "linux/amd64"]`, `platforms = ["linux/amd64"]`,
		"[tools.query]", "[tools.other]")

	third, err := rigged.resolver.Lock(t.Context(), fewer, first, resolve.Allowed{})
	if err != nil {
		t.Fatal(err)
	}

	if _, kept := third.Tools["query"]; kept || len(third.Tools["fmt"].Assets) != 1 {
		t.Errorf("a tool or a platform the manifest no longer has is still locked: %+v", third.Tools)
	}
}

func TestLockRefuses(t *testing.T) {
	t.Parallel()

	for title, test := range map[string]struct {
		edits []string
		want  error
	}{
		"a tool that keeps authenticity": {
			[]string{"provides = { query = \"query-{os}-{arch}\" }\nopt-out.authenticity = \"not signed\"", `provides = { query = "query-{os}-{arch}" }`},
			resolve.ErrUnverified,
		},
		"a name that is not in the archive": {[]string{`"fmt/bin/fmt"`, `"fmt/bin/other"`}, resolve.ErrDescription},
		"a name that is not executable":     {[]string{`"fmt/bin/fmt"`, `"fmt/README"`}, resolve.ErrDescription},
		"a format hermetic does not unpack": {[]string{`unpack = "tar.gz"`, `unpack = "rar"`}, resolve.ErrDescription},
		"a file that is not the format":     {[]string{`unpack = "none"`, `unpack = "tar.gz"`}, store.ErrUnsupported},
		"a version nobody published":        {[]string{`version = "v0.9.0"`, `version = "v0.9.9"`}, fetch.ErrStatus},
	} {
		t.Run(title, func(t *testing.T) {
			t.Parallel()

			rigged := newRig(t)

			lock, err := rigged.resolver.Lock(
				t.Context(),
				rigged.manifestFor(t, test.edits...),
				lockfile.Lock{},
				resolve.Allowed{},
			)
			if !errors.Is(err, test.want) {
				t.Errorf("Lock = %v, want %v", err, test.want)
			}

			if len(lock.Tools) != 0 {
				t.Errorf("a refused lock still holds %d tools", len(lock.Tools))
			}
		})
	}
}

func TestLockFetchesNothingForAToolItRefuses(t *testing.T) {
	t.Parallel()

	rigged := newRig(t)
	kept := rigged.manifestFor(
		t,
		"provides = { fmt = \"fmt/bin/fmt\" }\nnames.os = { darwin = \"macOS\" }\nopt-out.authenticity = \"not signed\"",
		"provides = { fmt = \"fmt/bin/fmt\" }\nnames.os = { darwin = \"macOS\" }",
	)

	if _, err := rigged.resolver.Lock(
		t.Context(),
		kept,
		lockfile.Lock{},
		resolve.Allowed{},
	); !errors.Is(
		err,
		resolve.ErrUnverified,
	) {
		t.Fatalf("Lock = %v, want ErrUnverified", err)
	}

	if got := rigged.publisher.Requests("/fmt/v1.4.2/fmt_linux_amd64.tar.gz"); got != 0 {
		t.Errorf("the refused tool was fetched %d times", got)
	}
}

func TestAnEntryThatNamesNoExecutableIsToldWhichThereAre(t *testing.T) {
	t.Parallel()

	rigged := newRig(t)

	_, err := rigged.resolver.Lock(
		t.Context(),
		rigged.manifestFor(t, `"fmt/bin/fmt"`, `"fmt/bin/other"`),
		lockfile.Lock{},
		resolve.Allowed{},
	)
	if !errors.Is(err, resolve.ErrDescription) || !strings.Contains(err.Error(), "its executable files: fmt/bin/fmt") {
		t.Fatalf("Lock = %v, want the executable the archive holds named", err)
	}
}

func TestAnEntryForWindowsIsToldWhichProgramsThereAre(t *testing.T) {
	t.Parallel()

	rigged := newRig(t)

	// An archive made on Windows marks nothing executable.
	rigged.publisher.Set("/fmt/v1.4.2/fmt_windows_amd64.tar.gz", releasetest.TarGz(t,
		releasetest.File{Name: "fmt/bin/fmt.exe", Body: "fmt for Windows"},
		releasetest.File{Name: "fmt/README", Body: "read me"}))

	_, err := rigged.resolver.Lock(
		t.Context(),
		rigged.manifestFor(t,
			`platforms = ["darwin/arm64", "linux/amd64"]`, `platforms = ["windows/amd64"]`,
			`"fmt/bin/fmt"`, `"fmt.exe"`),
		lockfile.Lock{},
		resolve.Allowed{},
	)
	if !errors.Is(err, resolve.ErrDescription) ||
		!strings.Contains(err.Error(), "its executable files: fmt/bin/fmt.exe") {
		t.Fatalf("Lock = %v, want the program the archive holds named", err)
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

// A program says what it was built for, and a platform runs its own: a file
// whose name is right and whose program is another machine's is refused when
// the lock is written, not the day it is run.
func TestLockRefusesAProgramBuiltForAnotherMachine(t *testing.T) {
	t.Parallel()

	const (
		both       = `platforms = ["darwin/arm64", "linux/amd64"]`
		windowsARM = `platforms = ["windows/arm64"]`
		direct     = `unpack = "none"`
		hint       = `; a platform that runs it under emulation says so, in the platform's table of the entry ` +
			`(platform.%[1]q): opt-out.emulation = "<why>", which add writes for ` +
			`--opt-out emulation@%[1]s="<why>", in what `
	)

	emulating := func(target string) string {
		return direct + "\n" + `platform."` + target + `".opt-out.emulation = "the publisher builds it for one"`
	}

	for title, test := range map[string]struct {
		files map[string][]byte
		edits []string
		// refused is what the error says, and empty for a lock that is written.
		refused string
	}{
		"its own": {
			files: map[string][]byte{
				"query-linux-amd64":  machinetest.Program(t, "linux", "amd64"),
				"query-darwin-arm64": machinetest.Program(t, "darwin", "arm64"),
			},
		},
		"a universal program of macOS": {
			files: map[string][]byte{"query-darwin-arm64": machinetest.Program(t, "darwin", "amd64", "arm64")},
		},
		"another architecture's": {
			files: map[string][]byte{"query-linux-amd64": machinetest.Program(t, "linux", "arm64")},
			refused: `query, at "query-linux-amd64", is a program built for linux/arm64, and linux/amd64 runs one ` +
				`built for linux/amd64` + fmt.Sprintf(hint, "linux/amd64"),
		},
		"another system's": {
			files:   map[string][]byte{"query-linux-amd64": machinetest.Program(t, "darwin", "amd64")},
			refused: "is a program built for darwin/amd64, and linux/amd64 runs one built for linux/amd64, in what ",
		},
		"an architecture of macOS hermetic has no platform for": {
			files: map[string][]byte{"query-darwin-arm64": machinetest.Program(t, "darwin", "amd64")},
			refused: "is a program built for darwin/amd64, and darwin/arm64 runs one built for darwin/arm64" +
				fmt.Sprintf(hint, "darwin/arm64"),
		},
		"a universal program without the platform's": {
			files:   map[string][]byte{"query-linux-amd64": machinetest.Program(t, "darwin", "amd64", "arm64")},
			refused: "is a program built for darwin/amd64+arm64, and linux/amd64 runs one built for linux/amd64, in ",
		},
		"another architecture's, on Windows": {
			files: map[string][]byte{"query-windows-arm64": machinetest.Program(t, "windows", "amd64")},
			edits: []string{both, windowsARM},
			refused: "is a program built for windows/amd64, and windows/arm64 runs one built for windows/arm64" +
				fmt.Sprintf(hint, "windows/arm64"),
		},
		"another architecture's, where the platform gives emulation up": {
			files: map[string][]byte{"query-windows-arm64": machinetest.Program(t, "windows", "amd64")},
			edits: []string{both, windowsARM, direct, emulating("windows/arm64")},
		},
		"an architecture hermetic has no platform for, where the platform gives emulation up": {
			files: map[string][]byte{
				"query-linux-amd64":  machinetest.Program(t, "linux", "amd64"),
				"query-darwin-arm64": machinetest.Program(t, "darwin", "amd64"),
			},
			edits: []string{direct, emulating("darwin/arm64")},
		},
		"another architecture's, where another platform gives emulation up": {
			files: map[string][]byte{
				"query-linux-amd64":  machinetest.Program(t, "linux", "arm64"),
				"query-darwin-arm64": machinetest.Program(t, "darwin", "arm64"),
			},
			edits: []string{direct, emulating("darwin/arm64")},
			refused: "is a program built for linux/arm64, and linux/amd64 runs one built for linux/amd64" +
				fmt.Sprintf(hint, "linux/amd64"),
		},
		"another system's, where the platform gives emulation up": {
			files:   map[string][]byte{"query-windows-arm64": machinetest.Program(t, "linux", "arm64")},
			edits:   []string{both, windowsARM, direct, emulating("windows/arm64")},
			refused: "is a program built for linux/arm64, and windows/arm64 runs one built for windows/arm64, in what ",
		},
	} {
		t.Run(title, func(t *testing.T) {
			t.Parallel()

			rigged := newRig(t)

			for name, content := range test.files {
				rigged.publisher.Set("/query/v0.9.0/"+name, content)
			}

			from := rigged.manifestFor(t, test.edits...)
			delete(from.Tools, "fmt")

			lock, err := rigged.resolver.Lock(t.Context(), from, lockfile.Lock{}, resolve.Allowed{})

			if test.refused == "" {
				if err != nil {
					t.Fatalf("Lock = %v, want a lock", err)
				}

				// Giving emulation up changes no file: the platform's own.
				for target, asset := range lock.Tools["query"].Assets {
					if !strings.HasSuffix(asset.URL, "query-"+target.OS()+"-"+target.Arch()) {
						t.Errorf("%s is locked to %s", target, asset.URL)
					}
				}

				return
			}

			if !errors.Is(err, resolve.ErrDescription) || !strings.Contains(err.Error(), test.refused) {
				t.Fatalf("Lock = %v, want a description refused saying %q", err, test.refused)
			}
		})
	}
}

// A tool with no build for a platform is locked there to another's file, which
// the platform's table names, once emulation is given up for it.
func TestLockTakesAnotherPlatformsFileWhereEmulationIsGivenUp(t *testing.T) {
	t.Parallel()

	rigged := newRig(t)
	rigged.publisher.Set("/query/v0.9.0/query-windows-amd64", machinetest.Program(t, "windows", "amd64"))

	named := `unpack = "none"` + "\n" + `platform."windows/arm64" = { source = "` + rigged.publisher.URL +
		`/query/{version}/query-windows-amd64", provides = { query = "query-windows-amd64" }`

	lock := func(table string) (lockfile.Lock, error) {
		from := rigged.manifestFor(t,
			`platforms = ["darwin/arm64", "linux/amd64"]`, `platforms = ["windows/amd64", "windows/arm64"]`,
			`unpack = "none"`, table)
		delete(from.Tools, "fmt")

		return rigged.resolver.Lock(t.Context(), from, lockfile.Lock{}, resolve.Allowed{})
	}

	_, refused := lock(named + " }")
	if refused == nil || !errors.Is(refused, resolve.ErrDescription) || !strings.Contains(refused.Error(),
		"is a program built for windows/amd64, and windows/arm64 runs one built for") {
		t.Fatalf("Lock = %v, want the other platform's program refused", refused)
	}

	locked, err := lock(named + `, opt-out = { emulation = "no arm64 build" } }`)
	if err != nil {
		t.Fatal(err)
	}

	for target, asset := range locked.Tools["query"].Assets {
		if !strings.HasSuffix(asset.URL, "/query-windows-amd64") {
			t.Errorf("%s is locked to %s", target, asset.URL)
		}
	}
}

// A file is no longer than what a package may hold, whoever serves it and
// however long it says it is: a lock names the address that served more, and
// keeps nothing of it.
func TestLockRefusesAFileLongerThanAPackageMayHold(t *testing.T) {
	t.Parallel()

	const most = 1 << 12

	rigged := newRig(t)
	base := t.TempDir()
	storetest.Writable(t, base)

	held, err := store.Open(store.Places{
		Trees: filepath.Join(base, "store"), Blobs: filepath.Join(base, "store"),
	}, store.Limits{TreeBytes: most})
	if err != nil {
		t.Fatal(err)
	}

	rigged.resolver.Store = held
	long := []byte(strings.Repeat("a", most+1))

	rigged.publisher.Set("/query/v0.9.0/query-linux-amd64", long)
	rigged.publisher.Set("/query/v0.9.0/query-darwin-arm64", long)

	_, err = rigged.resolver.Lock(t.Context(), rigged.manifestFor(t), lockfile.Lock{}, resolve.Allowed{})
	if !errors.Is(err, store.ErrTooLarge) ||
		!strings.Contains(err.Error(), rigged.publisher.URL+"/query/v0.9.0/query-") ||
		!strings.Contains(err.Error(), "4096 bytes") {
		t.Fatalf("Lock = %v; want ErrTooLarge naming the address and 4096 bytes", err)
	}

	if _, found, looked := held.Blob(digest.Of(long)); found || looked != nil {
		t.Errorf("the refused file is a blob of the store: %v, %v", found, looked)
	}

	// At the length itself it locks.
	rigged.publisher.Set("/query/v0.9.0/query-linux-amd64", long[:most])
	rigged.publisher.Set("/query/v0.9.0/query-darwin-arm64", long[:most])

	if _, err = rigged.resolver.Lock(
		t.Context(),
		rigged.manifestFor(t),
		lockfile.Lock{},
		resolve.Allowed{},
	); err != nil {
		t.Errorf("Lock of the longest file: %v", err)
	}
}
