package root_test

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/forkcloser/hermetic/internal/root"
)

// nowhere is a platform that gives hermetic no place: a root that is named must
// never ask it.
func nowhere() (root.Locations, error) {
	return root.Locations{}, errNowhere
}

var errNowhere = errors.New("asked for the platform's locations")

func TestRead(t *testing.T) {
	t.Parallel()

	home := filepath.Join(t.TempDir(), "home")
	project := filepath.Join(t.TempDir(), "project")

	settings, err := root.Read([]string{
		"PATH=/usr/bin",
		"HERMETICAL=not ours: no underscore",
		root.HomeVariable + "=" + home + string(filepath.Separator),
		root.ProjectVariable + "=" + project,
		root.OfflineVariable + "=1",
	}, nowhere)
	if err != nil {
		t.Fatal(err)
	}

	if named, one := settings.Root.Home(); named != home || !one || settings.Root.Config() != home {
		t.Errorf("root = %q, %v, configuration in %q; want all of it in %q", named, one, settings.Root.Config(), home)
	}

	if settings.Project != project || !settings.Offline {
		t.Errorf("project = %q, offline = %v", settings.Project, settings.Offline)
	}
}

func TestVariables(t *testing.T) {
	t.Parallel()

	home := filepath.Join(t.TempDir(), "home")
	project := filepath.Join(t.TempDir(), "project")

	said, err := root.Variables([]string{
		root.HomeVariable + "=" + filepath.Join(home, "..", "home") + string(filepath.Separator),
		root.ProjectVariable + "=" + project + string(filepath.Separator) + ".",
		root.OfflineVariable + "=1",
		root.OfflineVariable + "=0",
		root.GitHubTokenVariable + "=a token",
	})
	if err != nil {
		t.Fatal(err)
	}

	if want := (root.Said{Home: home, Named: true, Project: project, GitHubToken: "a token"}); said != want {
		t.Errorf("Variables = %+v, want %+v", said, want)
	}

	// No root named is not a root named by nothing.
	if none, err := root.Variables([]string{"PATH=/usr/bin"}); err != nil || none != (root.Said{}) {
		t.Errorf("Variables, with none of hermetic's = %+v, %v", none, err)
	}
}

func TestReadDefaults(t *testing.T) {
	t.Parallel()

	settings, err := root.Read([]string{root.HomeVariable + "=" + t.TempDir(), root.OfflineVariable + "=0"}, nowhere)
	if err != nil {
		t.Fatal(err)
	}

	if settings.Project != "" || settings.Offline {
		t.Errorf("project = %q, offline = %v; want neither", settings.Project, settings.Offline)
	}
}

func TestReadRefuses(t *testing.T) {
	t.Parallel()

	home := root.HomeVariable + "=" + t.TempDir()

	for name, test := range map[string]struct {
		environ []string
		want    error
	}{
		"an empty root":       {[]string{root.HomeVariable + "="}, root.ErrValue},
		"a relative root":     {[]string{root.HomeVariable + "=relative/home"}, root.ErrValue},
		"a relative project":  {[]string{home, root.ProjectVariable + "=project"}, root.ErrValue},
		"offline, misspelt":   {[]string{home, root.OfflineVariable + "=true"}, root.ErrValue},
		"an unknown variable": {[]string{home, "HERMETIC_HOMR=/elsewhere"}, root.ErrUnknownVariable},
		"the old root's name": {[]string{home, "HERMETIC_ROOT_DIR=/elsewhere"}, root.ErrUnknownVariable},
		"a bare prefix":       {[]string{home, "HERMETIC_=1"}, root.ErrUnknownVariable},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			if _, err := root.Read(test.environ, nowhere); !errors.Is(err, test.want) {
				t.Errorf("Read(%q) = %v, want %v", test.environ, err, test.want)
			}

			if _, err := root.Variables(test.environ); !errors.Is(err, test.want) {
				t.Errorf("Variables(%q) = %v, want %v", test.environ, err, test.want)
			}
		})
	}
}

func TestPathsStayUnderTheRoot(t *testing.T) {
	t.Parallel()

	home := t.TempDir()

	settings, err := root.Read([]string{root.HomeVariable + "=" + home}, nowhere)
	if err != nil {
		t.Fatal(err)
	}

	here := settings.Root.Checkout("/repositories/one/.git", "/repositories/one")
	worktree := settings.Root.Checkout("/repositories/one/.git", "/repositories/one/worktree")
	other := settings.Root.Checkout("/repositories/two/.git", "/repositories/two")

	// A cache of the downloads holds nothing hermetic runs from.
	if into, err := filepath.Rel(settings.Root.Downloads(), settings.Root.Store()); err != nil ||
		!strings.HasPrefix(into, "..") {
		t.Errorf("the store, %q, is under the downloads, %q", settings.Root.Store(), settings.Root.Downloads())
	}

	if into, err := filepath.Rel(settings.Root.Store(), settings.Root.Downloads()); err != nil ||
		!strings.HasPrefix(into, "..") {
		t.Errorf("the downloads, %q, are under the store, %q", settings.Root.Downloads(), settings.Root.Store())
	}

	for _, path := range []string{settings.Root.Store(), here, worktree, other} {
		if !strings.HasPrefix(path, home+string(filepath.Separator)) {
			t.Errorf("%q is not under the root %q", path, home)
		}
	}

	if filepath.Dir(filepath.Dir(here)) != filepath.Dir(filepath.Dir(worktree)) {
		t.Errorf("two checkouts of one repository do not share its directory:\n%s\n%s", here, worktree)
	}

	if here == worktree || filepath.Dir(filepath.Dir(here)) == filepath.Dir(filepath.Dir(other)) {
		t.Errorf("distinct checkouts or repositories share a directory:\n%s\n%s\n%s", here, worktree, other)
	}
}

func TestAnUnnamedRootIsAtThePlatformsLocations(t *testing.T) {
	t.Parallel()

	base := t.TempDir()
	places := root.Locations{
		Config: filepath.Join(base, "config") + string(filepath.Separator),
		Data:   filepath.Join(base, "data"),
		State:  filepath.Join(base, "state"),
		Cache:  filepath.Join(base, "cache"),
	}

	settings, err := root.Read([]string{"PATH=/usr/bin"}, func() (root.Locations, error) { return places, nil })
	if err != nil {
		t.Fatal(err)
	}

	if named, one := settings.Root.Home(); one {
		t.Errorf("the root has one directory, %q; want none", named)
	}

	for path, under := range map[string]string{
		settings.Root.Config():             filepath.Join(base, "config"),
		settings.Root.Store():              filepath.Join(base, "data"),
		settings.Root.Downloads():          filepath.Join(base, "cache"),
		settings.Root.Checkout("/r", "/r"): filepath.Join(base, "state"),
	} {
		if path != under && !strings.HasPrefix(path, under+string(filepath.Separator)) {
			t.Errorf("%q is not under %q", path, under)
		}
	}
}

func TestAnUnnamedRootRefuses(t *testing.T) {
	t.Parallel()

	if _, err := root.Read(nil, nowhere); !errors.Is(err, errNowhere) {
		t.Errorf("a platform with no place: Read = %v, want its error", err)
	}

	if _, err := root.Read(nil, nil); !errors.Is(err, root.ErrValue) {
		t.Errorf("no platform at all: Read = %v, want ErrValue", err)
	}

	relative := func() (root.Locations, error) {
		return root.Locations{Config: "/config", Data: "data", State: "/state", Cache: "/cache"}, nil
	}

	if _, err := root.Read(nil, relative); !errors.Is(err, root.ErrValue) {
		t.Errorf("a relative location: Read = %v, want ErrValue", err)
	}
}

func TestARootAnEarlierHermeticKeptIsRefused(t *testing.T) {
	t.Parallel()

	for _, left := range []string{"hermetic.yaml", "aqua-checksums.json"} {
		home := filepath.Join(t.TempDir(), "it's here")

		if err := os.MkdirAll(home, 0o755); err != nil {
			t.Fatal(err)
		}

		if err := os.WriteFile(filepath.Join(home, left), nil, 0o600); err != nil {
			t.Fatal(err)
		}

		_, named := root.Read([]string{root.HomeVariable + "=" + home}, nowhere)

		_, unnamed := root.Read(nil, func() (root.Locations, error) {
			elsewhere := t.TempDir()

			return root.Locations{Config: elsewhere, Data: home, State: elsewhere, Cache: elsewhere}, nil
		})

		for _, err := range []error{named, unnamed} {
			if !errors.Is(err, root.ErrLegacy) {
				t.Fatalf("with %s in the root: Read = %v, want ErrLegacy", left, err)
			}

			// What it says to run removes that directory, whatever its name holds.
			quoted := "'" + strings.ReplaceAll(home, "'", `'\''`) + "'"
			if runtime.GOOS == "windows" {
				quoted = "'" + strings.ReplaceAll(home, "'", "''") + "'"
			}

			if !strings.Contains(err.Error(), quoted) {
				t.Errorf("with %s in the root: %v does not name %s", left, err, quoted)
			}
		}
	}

	// The new one's own files are no earlier hermetic's.
	home := t.TempDir()
	if err := os.WriteFile(filepath.Join(home, "hermetic.toml"), nil, 0o600); err != nil {
		t.Fatal(err)
	}

	if _, err := root.Read([]string{root.HomeVariable + "=" + home}, nowhere); err != nil {
		t.Errorf("a root with a global manifest: Read = %v", err)
	}
}

// A root is a directory whatever its name holds: the records of what is used
// under one named as a file pattern are its own, never those of the roots that
// pattern would match.
func TestEveryUsesReadsTheRootItIsOf(t *testing.T) {
	t.Parallel()

	beside := t.TempDir()

	at := func(name string) root.Root {
		settings, err := root.Read([]string{root.HomeVariable + "=" + filepath.Join(beside, name)}, nowhere)
		if err != nil {
			t.Fatal(err)
		}

		return settings.Root
	}

	one := at("r1")
	record := one.Uses("/repositories/one/.git", "/repositories/one")
	checkouts := filepath.Dir(filepath.Dir(record))
	projects := filepath.Dir(filepath.Dir(checkouts))

	// A file where a directory is expected is no working tree's.
	if err := errors.Join(
		os.MkdirAll(filepath.Dir(record), 0o755),
		os.WriteFile(record, nil, 0o600),
		os.WriteFile(filepath.Join(checkouts, "stray"), nil, 0o600),
		os.WriteFile(filepath.Join(projects, "stray"), nil, 0o600),
	); err != nil {
		t.Fatal(err)
	}

	// A working tree prepared for nothing yet has its directory and no record:
	// its file is named all the same.
	unrecorded := one.Uses("/repositories/one/.git", "/repositories/one/worktree")
	if err := os.MkdirAll(filepath.Dir(unrecorded), 0o755); err != nil {
		t.Fatal(err)
	}

	want := []string{record, unrecorded}
	slices.Sort(want)

	if records, err := one.EveryUses(); err != nil || !slices.Equal(records, want) {
		t.Errorf("EveryUses = %q, %v; want %q", records, err, want)
	}

	for _, name := range []string{"r[0-9]", "r[x", "nothing"} {
		if records, err := at(name).EveryUses(); err != nil || len(records) != 0 {
			t.Errorf("EveryUses of the root %s, which holds nothing = %q, %v; want none", name, records, err)
		}
	}
}
