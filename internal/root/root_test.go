package root_test

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/forkcloser/hermetic/internal/root"
)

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
	})
	if err != nil {
		t.Fatal(err)
	}

	if settings.Root.Dir() != home {
		t.Errorf("root = %q, want %q", settings.Root.Dir(), home)
	}

	if settings.Project != project || !settings.Offline {
		t.Errorf("project = %q, offline = %v", settings.Project, settings.Offline)
	}
}

func TestReadDefaults(t *testing.T) {
	t.Parallel()

	settings, err := root.Read([]string{root.HomeVariable + "=" + t.TempDir(), root.OfflineVariable + "=0"})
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
		"no root":             {nil, root.ErrValue},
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

			if _, err := root.Read(test.environ); !errors.Is(err, test.want) {
				t.Errorf("Read(%q) = %v, want %v", test.environ, err, test.want)
			}
		})
	}
}

func TestPathsStayUnderTheRoot(t *testing.T) {
	t.Parallel()

	home := t.TempDir()

	settings, err := root.Read([]string{root.HomeVariable + "=" + home})
	if err != nil {
		t.Fatal(err)
	}

	here := settings.Root.Checkout("/repositories/one/.git", "/repositories/one")
	worktree := settings.Root.Checkout("/repositories/one/.git", "/repositories/one/worktree")
	other := settings.Root.Checkout("/repositories/two/.git", "/repositories/two")

	for _, path := range []string{settings.Root.Store(), settings.Root.Verified(), here, worktree, other} {
		if !strings.HasPrefix(path, home+string(filepath.Separator)) {
			t.Errorf("%q is not under the root %q", path, home)
		}
	}

	if strings.HasPrefix(settings.Root.Verified(), settings.Root.Store()) {
		t.Error("the verified records are inside the store, where a restored cache would bring its own")
	}

	if filepath.Dir(filepath.Dir(here)) != filepath.Dir(filepath.Dir(worktree)) {
		t.Errorf("two checkouts of one repository do not share its directory:\n%s\n%s", here, worktree)
	}

	if here == worktree || filepath.Dir(filepath.Dir(here)) == filepath.Dir(filepath.Dir(other)) {
		t.Errorf("distinct checkouts or repositories share a directory:\n%s\n%s\n%s", here, worktree, other)
	}
}
