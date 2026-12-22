package manifest_test

import (
	"errors"
	"testing"

	"github.com/forkcloser/hermetic/internal/manifest"
)

const header = "schema = 1\nplatforms = [\"darwin/arm64\", \"linux/amd64\", \"windows/amd64\"]\n"

func TestSystemNamesProgramsOfTheHost(t *testing.T) {
	t.Parallel()

	parsed, err := manifest.Parse([]byte(header + `
[system.darwin]
git = "/usr/bin/git"
xcode-select = "/usr/bin/xcode-select"

[system.linux]
git = "/usr/bin/git"

[system.windows]
cmd = 'C:\Windows\System32\cmd.exe'
`))
	if err != nil {
		t.Fatal(err)
	}

	for system, want := range map[string]map[string]string{
		"darwin":  {"git": "/usr/bin/git", "xcode-select": "/usr/bin/xcode-select"},
		"linux":   {"git": "/usr/bin/git"},
		"windows": {"cmd": `C:\Windows\System32\cmd.exe`},
	} {
		if got := parsed.System[system]; len(got) != len(want) {
			t.Errorf("system.%s = %v, want %v", system, got, want)
		}

		for name, file := range want {
			if got := parsed.System[system][name]; got != file {
				t.Errorf("system.%s.%s = %q, want %q", system, name, got, file)
			}
		}
	}
}

func TestSystemRefusesWhatIsNotOneFile(t *testing.T) {
	t.Parallel()

	for title, table := range map[string]string{
		"an unknown operating system": "[system.plan9]\nrc = \"/bin/rc\"\n",
		"a platform for a system":     "[system.\"linux/amd64\"]\nsh = \"/bin/sh\"\n",
		"a name looked up":            "[system.linux]\ngit = \"git\"\n",
		"a path from here":            "[system.linux]\ngit = \"./git\"\n",
		"a path not written one way":  "[system.linux]\ngit = \"/usr/bin/../bin/git\"\n",
		"a directory's trailing":      "[system.linux]\ngit = \"/usr/bin/\"\n",
		"the root":                    "[system.linux]\ngit = \"/\"\n",
		"a placeholder":               "[system.linux]\ngit = \"{project}/git\"\n",
		"a name with a slash":         "[system.linux]\n\"bin/git\" = \"/usr/bin/git\"\n",
		"hermetic's own name":         "[system.linux]\nhermetic = \"/usr/bin/hermetic\"\n",
		"Windows, a Unix path":        "[system.windows]\ngit = \"/usr/bin/git\"\n",
		"Windows, forward slashes":    "[system.windows]\ncmd = \"C:/Windows/System32/cmd.exe\"\n",
		"Windows, no drive":           "[system.windows]\ncmd = 'Windows\\System32\\cmd.exe'\n",
		"Unix, a Windows path":        "[system.darwin]\ncmd = 'C:\\Windows\\System32\\cmd.exe'\n",
		"a list of paths":             "[system.linux]\ngit = [\"/usr/bin/git\"]\n",
	} {
		if _, err := manifest.Parse([]byte(header + "\n" + table)); !errors.Is(err, manifest.ErrInvalid) {
			t.Errorf("%s: %v, want %v", title, err, manifest.ErrInvalid)
		}
	}
}

func TestAProgramOfTheHostIsADecision(t *testing.T) {
	t.Parallel()

	decisions := func(table string) string {
		parsed, err := manifest.Parse([]byte(header + "\n" + table))
		if err != nil {
			t.Fatal(err)
		}

		return parsed.Decisions().String()
	}

	none := decisions("")
	git := decisions("[system.linux]\ngit = \"/usr/bin/git\"\n")

	// What a name runs is what an approval is of: a program named, the file it
	// is, and the system it is named for each change it.
	for title, other := range map[string]string{
		"another file":   decisions("[system.linux]\ngit = \"/usr/local/bin/git\"\n"),
		"another name":   decisions("[system.linux]\ngit2 = \"/usr/bin/git\"\n"),
		"another system": decisions("[system.darwin]\ngit = \"/usr/bin/git\"\n"),
		"none":           none,
	} {
		if other == git {
			t.Errorf("%s decides the same as system.linux.git = /usr/bin/git", title)
		}
	}

	if again := decisions("[system.linux]\ngit = \"/usr/bin/git\"\n"); again != git {
		t.Error("the same manifest decides two things")
	}
}

func TestAnIncludeNamesProgramsOfTheHost(t *testing.T) {
	t.Parallel()

	parse := func(content string) manifest.Manifest {
		parsed, err := manifest.Parse([]byte(content))
		if err != nil {
			t.Fatal(err)
		}

		return parsed
	}

	including := header + "\n[[include]]\npath = \"base.toml\"\n"
	base := parse(header + "\n[system.linux]\ngit = \"/usr/bin/git\"\nsh = \"/bin/sh\"\n")

	// What the include names is the project's, with what the project names
	// itself; a program both name the same way is one.
	own := parse(including + "\n[system.linux]\nsh = \"/bin/sh\"\nsed = \"/usr/bin/sed\"\n")

	merged, err := own.Merge([]manifest.Included{{Path: "base.toml", Manifest: base}})
	if err != nil {
		t.Fatal(err)
	}

	for name, file := range map[string]string{"git": "/usr/bin/git", "sh": "/bin/sh", "sed": "/usr/bin/sed"} {
		if got := merged.System["linux"][name]; got != file {
			t.Errorf("merged system.linux.%s = %q, want %q", name, got, file)
		}
	}

	if len(own.System["linux"]) != 2 {
		t.Errorf("merging changed the manifest merged from: %v", own.System)
	}

	// Named two ways, nothing decides which.
	other := parse(including + "\n[system.linux]\nsh = \"/usr/bin/dash\"\n")
	if _, err = other.Merge(
		[]manifest.Included{{Path: "base.toml", Manifest: base}},
	); !errors.Is(
		err,
		manifest.ErrInvalid,
	) {
		t.Errorf("a program named two ways: %v, want %v", err, manifest.ErrInvalid)
	}
}
