package manifest_test

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"testing"

	"github.com/forkcloser/hermetic/internal/manifest"
)

// The environment an include sets is the project's, with the project's own:
// what the project adds to PATH comes first, and what is said twice the same is
// said once.
func TestAnIncludeSetsTheEnvironment(t *testing.T) {
	t.Parallel()

	parse := func(content string) manifest.Manifest {
		parsed, err := manifest.Parse([]byte(content))
		if err != nil {
			t.Fatal(err)
		}

		return parsed
	}

	merge := func(own, base manifest.Manifest) (manifest.Manifest, error) {
		return own.Merge([]manifest.Included{{Path: "base.toml", Manifest: base}})
	}

	including := "\n[[include]]\npath = \"base.toml\"\n"

	base := parse(header + `path = ["{project}/.build/tools", "{project}/scripts"]
env = { GOFLAGS = "-mod=readonly", MODE = "plain" }
pass-env = ["TMPDIR", "TOKEN"]
`)

	own := parse(header + `path = ["{project}/scripts"]
env = { MODE = "plain", WHERE = "{project}" }
pass-env = ["TOKEN"]
` + including)

	merged, err := merge(own, base)
	if err != nil {
		t.Fatal(err)
	}

	if want := []string{"{project}/scripts", "{project}/.build/tools"}; !slices.Equal(merged.Path, want) {
		t.Errorf("merged path = %v, want %v", merged.Path, want)
	}

	if want := []string{"TOKEN", "TMPDIR"}; !slices.Equal(merged.PassEnv, want) {
		t.Errorf("merged pass-env = %v, want %v", merged.PassEnv, want)
	}

	want := map[string]string{"GOFLAGS": "-mod=readonly", "MODE": "plain", "WHERE": "{project}"}
	if !maps.Equal(merged.Env, want) {
		t.Errorf("merged env = %v, want %v", merged.Env, want)
	}

	if len(own.Path) != 1 || len(own.PassEnv) != 1 || len(own.Env) != 2 {
		t.Errorf("merging changed the manifest merged from: %v, %v, %v", own.Path, own.PassEnv, own.Env)
	}

	// What an include sets is part of what is approved.
	alone, err := merge(parse(header+including), parse(header))
	if err != nil {
		t.Fatal(err)
	}

	for title, content := range map[string]string{
		"a variable":        "env = { MODE = \"plain\" }\n",
		"a passed variable": "pass-env = [\"TOKEN\"]\n",
		"a directory":       "path = [\"{project}/scripts\"]\n",
		"a host":            "[opt-out.tls-legacy]\n\"old.example.org\" = \"it has nothing better\"\n",
	} {
		with, mergeErr := merge(parse(header+including), parse(header+content))
		if mergeErr != nil {
			t.Fatal(mergeErr)
		}

		if with.Decisions() == alone.Decisions() {
			t.Errorf("an include that sets %s decides the same as one that sets nothing", title)
		}
	}

	// Set two ways, nothing decides which.
	other := parse(header + "env = { MODE = \"other\" }\n" + including)
	if _, err = merge(other, base); !errors.Is(err, manifest.ErrInvalid) {
		t.Errorf("a variable set two ways: %v, want %v", err, manifest.ErrInvalid)
	}

	// A host is held to one level: said twice the same it is said once, with
	// the reason the project gave, and at two levels nothing decides which.
	legacy := "\n[opt-out.tls-legacy]\n\"old.example.org\" = \"%s\"\n"

	twice, err := merge(
		parse(header+including+fmt.Sprintf(legacy, "the project's reason")),
		parse(header+fmt.Sprintf(legacy, "the include's")+"\"other.example.org\" = \"the include's\"\n"),
	)
	if err != nil {
		t.Fatal(err)
	}

	if want := map[string]manifest.Host{
		"old.example.org":   {GivesUp: manifest.OptOutTLSLegacy, Why: "the project's reason"},
		"other.example.org": {GivesUp: manifest.OptOutTLSLegacy, Why: "the include's"},
	}; !maps.Equal(twice.Hosts, want) {
		t.Errorf("merged hosts = %v, want %v", twice.Hosts, want)
	}

	classical := parse(header + including + "\n[opt-out.tls-classical]\n\"old.example.org\" = \"a long curve\"\n")
	if _, err = merge(classical, parse(header+fmt.Sprintf(legacy, "x"))); !errors.Is(err, manifest.ErrInvalid) {
		t.Errorf("a host held to two levels: %v, want %v", err, manifest.ErrInvalid)
	}

	// A package an include's variable names is one the project may not have.
	refers := parse(header + "env = { ROOT = \"{path:fmt}\" }\n" + `
[tools.fmt]
source = "https://example.org/fmt/{version}/fmt_{os}_{arch}.tar.gz"
version = "v1.4.2"
unpack = "tar.gz"
provides = { fmt = "bin/fmt" }
opt-out.authenticity = "not signed"
`)

	excluding := parse(header + "\n[[include]]\npath = \"base.toml\"\nexclude = [\"fmt\"]\n")
	if _, err = merge(excluding, refers); !errors.Is(err, manifest.ErrInvalid) {
		t.Errorf("a variable that names a package left out: %v, want %v", err, manifest.ErrInvalid)
	}
}

// Two packages that provide one name on a platform, and a package that provides
// the name of a program of the host, leave nobody to decide whose the name is.
// Two names that differ by case alone are one.
func TestAManifestWhoseNamesClash(t *testing.T) {
	t.Parallel()

	parse := func(content string) manifest.Manifest {
		parsed, err := manifest.Parse([]byte(content))
		if err != nil {
			t.Fatal(err)
		}

		return parsed
	}

	tool := func(name, provided, more string) string {
		return "\n[tools." + name + "]\nsource = \"https://example.org/" + name + "/{version}/" + name +
			"_{os}_{arch}.tar.gz\"\nversion = \"v1.0.0\"\nunpack = \"tar.gz\"\nprovides = { " + provided +
			" = \"bin/" + provided + "\" }\nopt-out.authenticity = \"not signed\"\n" + more
	}

	including := "\n[[include]]\npath = \"base.toml\"\n"
	base := parse(header + tool("fmt", "fmt", ""))

	for title, test := range map[string]struct {
		own   string
		clash bool
	}{
		"names of its own":                 {header + including + tool("lint", "lint", ""), false},
		"a name of the include's":          {header + including + tool("format", "fmt", ""), true},
		"a name it takes from the include": {header + including + tool("format", "fmt", "overrides = \"base.toml\"\n"), false},
		"a name it takes from the include, but for case": {
			header + including + tool("format", "FMT", "overrides = \"base.toml\"\n"), true,
		},
		"a name of the host's":                 {header + including + tool("shell", "sh", "") + "\n[system.linux]\nsh = \"/bin/sh\"\n", true},
		"a name of the include's but for case": {header + including + tool("format", "FMT", ""), true},
		"a name of the host's but for case": {
			header + including + tool("shell", "SH", "") + "\n[system.linux]\nsh = \"/bin/sh\"\n", true,
		},
		"a name of the host's elsewhere": {
			header + including + tool("shell", "sh", "exclude = { \"linux/amd64\" = \"the host's\" }\n") +
				"\n[system.linux]\nsh = \"/bin/sh\"\n", false,
		},
	} {
		merged, err := parse(test.own).Merge([]manifest.Included{{Path: "base.toml", Manifest: base}})
		if err != nil {
			t.Fatalf("%s: %v", title, err)
		}

		if err = merged.Clash(); errors.Is(err, manifest.ErrInvalid) != test.clash {
			t.Errorf("%s: Clash = %v, want a clash: %v", title, err, test.clash)
		}
	}
}
