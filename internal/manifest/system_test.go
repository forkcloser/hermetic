package manifest_test

import (
	"errors"
	"strings"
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
		"hermetic's name in capitals": "[system.linux]\nHermetic = \"/usr/bin/hermetic\"\n",
		"two names but for case":      "[system.linux]\ngit = \"/usr/bin/git\"\nGit = \"/opt/bin/git\"\n",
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

	// A name that is another's but for its case is one name twice, whichever
	// files the two are in: the project's and an include's, or two includes'.
	cased := parse(including + "\n[system.linux]\nSH = \"/bin/sh\"\n")
	if _, err = cased.Merge(
		[]manifest.Included{{Path: "base.toml", Manifest: base}},
	); !errors.Is(err, manifest.ErrInvalid) || !strings.Contains(err.Error(), "SH and sh differ by case alone") {
		t.Errorf("a program an include names in another case: %v", err)
	}

	two := parse(header + "\n[[include]]\npath = \"base.toml\"\n\n[[include]]\npath = \"more.toml\"\n")
	more := parse(header + "\n[system.linux]\nGit = \"/usr/bin/git\"\n")

	if _, err = two.Merge([]manifest.Included{
		{Path: "base.toml", Manifest: base},
		{Path: "more.toml", Manifest: more},
	}); !errors.Is(err, manifest.ErrInvalid) || !strings.Contains(err.Error(), `include "more.toml"`) ||
		!strings.Contains(err.Error(), "Git and git differ by case alone") {
		t.Errorf("a program two includes name in two cases: %v", err)
	}

	// The same name on another system is another name.
	elsewhere := parse(including + "\n[system.darwin]\nSH = \"/bin/sh\"\n")
	if _, err = elsewhere.Merge([]manifest.Included{{Path: "base.toml", Manifest: base}}); err != nil {
		t.Errorf("a name in another case on another system: %v", err)
	}
}

func TestAProgramAHostMayLack(t *testing.T) {
	t.Parallel()

	parse := func(table string) (manifest.Manifest, error) {
		return manifest.Parse([]byte(header + "\n" + table))
	}

	parsed, err := parse("[system.linux]\n" +
		"git = \"/usr/bin/git\"\n" +
		"gcc = { file = \"/usr/bin/gcc\", optional = true }\n" +
		"ld = { file = \"/usr/bin/ld\" }\n" +
		"as = { file = \"/usr/bin/as\", optional = false }\n")
	if err != nil {
		t.Fatal(err)
	}

	for name, file := range map[string]string{
		"git": "/usr/bin/git", "gcc": "/usr/bin/gcc", "ld": "/usr/bin/ld", "as": "/usr/bin/as",
	} {
		if got := parsed.System["linux"][name]; got != file {
			t.Errorf("system.linux.%s = %q, want %q", name, got, file)
		}

		if got := parsed.Optional["linux"][name]; got != (name == "gcc") {
			t.Errorf("system.linux.%s: optional = %v", name, got)
		}
	}

	for title, table := range map[string]string{
		"a table with no file":      "[system.linux]\ngcc = { optional = true }\n",
		"a key nobody knows":        "[system.linux]\ngcc = { file = \"/usr/bin/gcc\", maybe = true }\n",
		"optional, not true or not": "[system.linux]\ngcc = { file = \"/usr/bin/gcc\", optional = \"yes\" }\n",
		"a file that is no path":    "[system.linux]\ngcc = { file = \"gcc\", optional = true }\n",
		"a file that is a flag":     "[system.linux]\ngcc = { file = true }\n",
	} {
		if _, refused := parse(table); !errors.Is(refused, manifest.ErrInvalid) {
			t.Errorf("%s: %v, want %v", title, refused, manifest.ErrInvalid)
		}
	}

	// Whether a host may lack it is part of what an approval is of.
	must, err := parse("[system.linux]\ngcc = \"/usr/bin/gcc\"\n")
	if err != nil {
		t.Fatal(err)
	}

	may, err := parse("[system.linux]\ngcc = { file = \"/usr/bin/gcc\", optional = true }\n")
	if err != nil {
		t.Fatal(err)
	}

	if must.Decisions().String() == may.Decisions().String() {
		t.Error("a program a host may lack decides the same as one it must have")
	}

	// An include and the project say it the same way, or nothing decides.
	including := header + "\n[[include]]\npath = \"base.toml\"\n"

	for title, test := range map[string]struct {
		own  string
		want bool
	}{
		"the include alone": {"", true},
		"both, the same":    {"\n[system.linux]\ngcc = { file = \"/usr/bin/gcc\", optional = true }\n", true},
		"both, two ways":    {"\n[system.linux]\ngcc = \"/usr/bin/gcc\"\n", false},
	} {
		own, err := manifest.Parse([]byte(including + test.own))
		if err != nil {
			t.Fatal(err)
		}

		merged, err := own.Merge([]manifest.Included{{Path: "base.toml", Manifest: may}})
		if (err == nil) != test.want || (err != nil && !errors.Is(err, manifest.ErrInvalid)) {
			t.Errorf("%s: %v", title, err)
		}

		if test.want && !merged.Optional["linux"]["gcc"] {
			t.Errorf("%s: the merged manifest does not say a host may lack gcc", title)
		}
	}
}
