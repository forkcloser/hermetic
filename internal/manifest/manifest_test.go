package manifest_test

import (
	"errors"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/forkcloser/hermetic/internal/manifest"
	"github.com/forkcloser/hermetic/internal/platform"
)

const valid = `
schema = 1
platforms = ["darwin/arm64", "linux/amd64"]
path = ["{project}/.build/bin", "{project}/scripts"]
env = { TMPDIR = "{project}/.build/tmp", MODE = "plain" }
pass-env = ["GITHUB_TOKEN"]
requires = { hermetic = ">= 1.2.0" }

[tools.fmt]
source = "https://example.org/fmt/{version}/fmt_{os}_{arch}.tar.gz"
version = "v1.4.2"
unpack = "tar.gz"
provides = { fmt = "fmt_{os}_{arch}/bin/fmt", "fmt-lsp" = "fmt_{os}_{arch}/bin/lsp" }
names.os = { darwin = "macOS" }
names.arch = { amd64 = "x86_64" }
opt-out.authenticity = "not signed, no provenance"

[opt-out.tls-classical]
"example.org" = "it offers no hybrid key exchange"
`

func parse(t *testing.T, content string) manifest.Manifest {
	t.Helper()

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

func TestParse(t *testing.T) {
	t.Parallel()

	parsed := parse(t, valid)

	if got := []string{
		parsed.Platforms[0].String(),
		parsed.Platforms[1].String(),
	}; !slices.Equal(
		got,
		[]string{"darwin/arm64", "linux/amd64"},
	) {
		t.Errorf("platforms = %v", got)
	}

	if !slices.Equal(parsed.PassEnv, []string{"GITHUB_TOKEN"}) {
		t.Errorf("pass-env = %v", parsed.PassEnv)
	}

	want := map[string]string{"TMPDIR": "/work/project/.build/tmp", "MODE": "plain"}
	if got := parsed.Environment(manifest.Roots{Project: "/work/project"}, nil); !maps.Equal(got, want) {
		t.Errorf("Environment = %v, want %v", got, want)
	}

	fmt := parsed.Tools["fmt"]
	if fmt.Version != "v1.4.2" || fmt.Unpack != "tar.gz" || len(fmt.OptOut) != 1 {
		t.Errorf("tools.fmt = %+v", fmt)
	}
}

func TestAsset(t *testing.T) {
	t.Parallel()

	fmt := parse(t, valid).Tools["fmt"]

	for name, want := range map[string]struct {
		url      string
		provides map[string]string
	}{
		"darwin/arm64": {
			"https://example.org/fmt/v1.4.2/fmt_macOS_arm64.tar.gz",
			map[string]string{"fmt": "fmt_macOS_arm64/bin/fmt", "fmt-lsp": "fmt_macOS_arm64/bin/lsp"},
		},
		"linux/amd64": {
			"https://example.org/fmt/v1.4.2/fmt_linux_x86_64.tar.gz",
			map[string]string{"fmt": "fmt_linux_x86_64/bin/fmt", "fmt-lsp": "fmt_linux_x86_64/bin/lsp"},
		},
	} {
		described := fmt.Asset(platformNamed(t, name))
		if described.URL != want.url || !maps.Equal(described.Provides, want.provides) || described.Unpack != "tar.gz" {
			t.Errorf("Asset(%s) = %+v", name, described)
		}
	}
}

// A path may be written once with the names it answers to: the entry is the one
// that writes each name with the path.
func TestProvidesReadsAPathWithItsNames(t *testing.T) {
	t.Parallel()

	line := `provides = { fmt = "fmt_{os}_{arch}/bin/fmt", "fmt-lsp" = "fmt_{os}_{arch}/bin/lsp" }`
	if !strings.Contains(valid, line) {
		t.Fatalf("the valid manifest has no line %q", line)
	}

	listed := strings.Replace(valid, line,
		`provides = { "fmt_{os}_{arch}/bin/fmt" = ["fmt", "gofmt"], "fmt-lsp" = "fmt_{os}_{arch}/bin/lsp" }`, 1)

	got := parse(t, listed).Tools["fmt"].Provides

	want := map[string]string{
		"fmt": "fmt_{os}_{arch}/bin/fmt", "gofmt": "fmt_{os}_{arch}/bin/fmt", "fmt-lsp": "fmt_{os}_{arch}/bin/lsp",
	}
	if !maps.Equal(got, want) {
		t.Errorf("provides = %v, want %v", got, want)
	}
}

func TestParseRefuses(t *testing.T) {
	t.Parallel()

	// with returns the valid manifest with one line replaced, or removed.
	with := func(line, replacement string) string {
		if !strings.Contains(valid, line) {
			t.Fatalf("the valid manifest has no line %q", line)
		}

		return strings.Replace(valid, line, replacement, 1)
	}

	for title, test := range map[string]struct {
		content string
		want    error
	}{
		"not TOML":                             {"schema = ", manifest.ErrInvalid},
		"no schema":                            {with("schema = 1", ""), manifest.ErrInvalid},
		"a schema of zero":                     {with("schema = 1", "schema = 0"), manifest.ErrInvalid},
		"a newer schema":                       {with("schema = 1", "schema = 2"), manifest.ErrNewer},
		"an unknown key":                       {with("schema = 1", "schema = 1\nsystem-path = false"), manifest.ErrInvalid},
		"an unknown key of a tool":             {with(`version = "v1.4.2"`, "version = \"v1.4.2\"\nsealed = false"), manifest.ErrInvalid},
		"a key in another case":                {with(`pass-env = ["GITHUB_TOKEN"]`, `Pass-Env = ["GITHUB_TOKEN"]`), manifest.ErrInvalid},
		"an include that is a table":           {valid + "\n[include]\npath = \"base.toml\"\n", manifest.ErrInvalid},
		"a tool unsealed for no reason":        {with(`version = "v1.4.2"`, "version = \"v1.4.2\"\nunsealed = \" \""), manifest.ErrInvalid},
		"a tool unsealed by a switch":          {with(`version = "v1.4.2"`, "version = \"v1.4.2\"\nunsealed = true"), manifest.ErrInvalid},
		"a value of the wrong type":            {with(`pass-env = ["GITHUB_TOKEN"]`, `pass-env = "GITHUB_TOKEN"`), manifest.ErrInvalid},
		"no platform":                          {with(`platforms = ["darwin/arm64", "linux/amd64"]`, "platforms = []"), manifest.ErrInvalid},
		"an unknown platform":                  {with(`"linux/amd64"]`, `"linux/riscv64"]`), manifest.ErrInvalid},
		"a platform twice":                     {with(`"linux/amd64"]`, `"darwin/arm64"]`), manifest.ErrInvalid},
		"a path outside the project":           {with(`"{project}/scripts"`, `"/opt/homebrew/bin"`), manifest.ErrInvalid},
		"a path that climbs out":               {with(`"{project}/scripts"`, `"{project}/../bin"`), manifest.ErrInvalid},
		"a path that is two":                   {with(`"{project}/scripts"`, `"{project}/a:/opt/bin"`), manifest.ErrInvalid},
		"a path that is the project":           {with(`"{project}/scripts"`, `"{project}"`), manifest.ErrInvalid},
		"a path twice":                         {with(`"{project}/scripts"`, `"{project}/.build/bin"`), manifest.ErrInvalid},
		"a requirement with no bound":          {with(`">= 1.2.0"`, `"1.2.0"`), manifest.ErrInvalid},
		"a requirement of a range":             {with(`">= 1.2.0"`, `">= 1.2.0, < 2"`), manifest.ErrInvalid},
		"a requirement of something":           {with(`{ hermetic = ">= 1.2.0" }`, `{ just = ">= 1.2.0" }`), manifest.ErrInvalid},
		"PATH set":                             {with(`MODE = "plain"`, `PATH = "/elsewhere"`), manifest.ErrInvalid},
		"a hermetic variable set":              {with(`MODE = "plain"`, `HERMETIC_HOME = "/elsewhere"`), manifest.ErrInvalid},
		"a hermetic variable passed":           {with(`["GITHUB_TOKEN"]`, `["HERMETIC_OFFLINE"]`), manifest.ErrInvalid},
		"a hermetic variable in lower case":    {with(`["GITHUB_TOKEN"]`, `["hermetic_home"]`), manifest.ErrInvalid},
		"PATH passed in another case":          {with(`["GITHUB_TOKEN"]`, `["Path"]`), manifest.ErrInvalid},
		"the forge credential set":             {with(`MODE = "plain"`, `HERMETIC_GITHUB_TOKEN = "a-secret"`), manifest.ErrInvalid},
		"the forge credential in lower case":   {with(`["GITHUB_TOKEN"]`, `["hermetic_github_token"]`), manifest.ErrInvalid},
		"a variable passed twice":              {with(`["GITHUB_TOKEN"]`, `["GITHUB_TOKEN", "GITHUB_TOKEN"]`), manifest.ErrInvalid},
		"a variable's name with =":             {with(`["GITHUB_TOKEN"]`, `["A=B"]`), manifest.ErrInvalid},
		"an unknown placeholder":               {with(`MODE = "plain"`, `MODE = "{home}/x"`), manifest.ErrInvalid},
		"an asset placeholder in env":          {with(`MODE = "plain"`, `MODE = "{version}"`), manifest.ErrInvalid},
		"a lone brace":                         {with(`MODE = "plain"`, `MODE = "a{b"`), manifest.ErrInvalid},
		"a tool's name in capitals":            {with("[tools.fmt]", "[tools.Fmt]"), manifest.ErrInvalid},
		"a source over http":                   {with(`"https://example.org/fmt/`, `"http://example.org/fmt/`), manifest.ErrInvalid},
		"a source at a host in other letters":  {with(`"https://example.org/fmt/`, `"https://exаmple.org/fmt/`), manifest.ErrInvalid},
		"a source with a user before its host": {with(`"https://example.org/fmt/`, `"https://example.org@example.net/fmt/`), manifest.ErrInvalid},
		"a source with a placeholder for host": {with(`"https://example.org/fmt/`, `"https://{os}.example.org/fmt/`), manifest.ErrInvalid},
		"a source at a host in capitals":       {with(`"https://example.org/fmt/`, `"https://Example.org/fmt/`), manifest.ErrInvalid},
		"a source with no host":                {with(`"https://example.org/fmt/`, `"https:///fmt/`), manifest.ErrInvalid},
		"a source with * in its directory":     {with("example.org/fmt/{version}", "example.org/*/{version}"), manifest.ErrInvalid},
		"a source with {project}":              {with("fmt_{os}_{arch}.tar.gz", "{project}.tar.gz"), manifest.ErrInvalid},
		"no version":                           {with(`version = "v1.4.2"`, ""), manifest.ErrInvalid},
		"a version with a slash":               {with(`version = "v1.4.2"`, `version = "v1/../2"`), manifest.ErrInvalid},
		"no unpack":                            {with(`unpack = "tar.gz"`, ""), manifest.ErrInvalid},
		"nothing provided":                     {with(`provides = { fmt = "fmt_{os}_{arch}/bin/fmt", "fmt-lsp" = "fmt_{os}_{arch}/bin/lsp" }`, ""), manifest.ErrInvalid},
		"a provided name with a path":          {with(`"fmt-lsp" =`, `"bin/lsp" =`), manifest.ErrInvalid},
		"an outside link that climbs":          {with(`unpack = "tar.gz"`, "unpack = \"tar.gz\"\noutside-links = [\"../dev/fd\"]"), manifest.ErrInvalid},
		"an absolute outside link":             {with(`unpack = "tar.gz"`, "unpack = \"tar.gz\"\noutside-links = [\"/dev/fd\"]"), manifest.ErrInvalid},
		"an outside link named twice":          {with(`unpack = "tar.gz"`, "unpack = \"tar.gz\"\noutside-links = [\"dev/fd\", \"dev/fd\"]"), manifest.ErrInvalid},
		"a path that answers to no name":       {with(`"fmt-lsp" = "fmt_{os}_{arch}/bin/lsp"`, `"fmt_{os}_{arch}/bin/lsp" = []`), manifest.ErrInvalid},
		"a path that answers to a number":      {with(`"fmt-lsp" = "fmt_{os}_{arch}/bin/lsp"`, `"fmt_{os}_{arch}/bin/lsp" = [1]`), manifest.ErrInvalid},
		"a path that answers to a path":        {with(`"fmt-lsp" = "fmt_{os}_{arch}/bin/lsp"`, `"fmt_{os}_{arch}/bin/lsp" = ["bin/lsp"]`), manifest.ErrInvalid},
		"two provided names but for case":      {with(`"fmt-lsp" =`, `"FMT" =`), manifest.ErrInvalid},
		"hermetic's own name provided":         {with(`"fmt-lsp" =`, `"hermetic" =`), manifest.ErrInvalid},
		"hermetic's name in capitals":          {with(`"fmt-lsp" =`, `"Hermetic" =`), manifest.ErrInvalid},
		"a name provided twice":                {with(`"fmt-lsp" = "fmt_{os}_{arch}/bin/lsp"`, `"fmt_{os}_{arch}/bin/lsp" = ["fmt"]`), manifest.ErrInvalid},
		"a name provided by two paths":         {with(`"fmt-lsp" = "fmt_{os}_{arch}/bin/lsp"`, `"bin/a" = ["lsp"], "bin/b" = ["lsp"]`), manifest.ErrInvalid},
		"a climbing path with its names":       {with(`"fmt-lsp" = "fmt_{os}_{arch}/bin/lsp"`, `"../bin/lsp" = ["lsp"]`), manifest.ErrInvalid},
		"what is provided, a number":           {with(`"fmt-lsp" = "fmt_{os}_{arch}/bin/lsp"`, `"fmt-lsp" = 1`), manifest.ErrInvalid},
		"a provided path that climbs":          {with(`"fmt_{os}_{arch}/bin/lsp"`, `"../bin/lsp"`), manifest.ErrInvalid},
		"an absolute provided path":            {with(`"fmt_{os}_{arch}/bin/lsp"`, `"/bin/sh"`), manifest.ErrInvalid},
		"a name hermetic has not":              {with(`{ darwin = "macOS" }`, `{ macos = "macOS" }`), manifest.ErrInvalid},
		"a publisher's name, a path":           {with(`{ darwin = "macOS" }`, `{ darwin = "../x" }`), manifest.ErrInvalid},
		"an unknown protection":                {with("opt-out.authenticity", "opt-out.integrity"), manifest.ErrInvalid},
		"an opt-out with no reason":            {with(`"not signed, no provenance"`, `"  "`), manifest.ErrInvalid},
		"a host held to two levels": {
			valid + "\n[opt-out.tls-legacy]\n\"example.org\" = \"whatever it has\"\n", manifest.ErrInvalid,
		},
		"a host's protection given up by a tool": {
			with("opt-out.authenticity", "opt-out.tls-legacy = \"whatever it has\"\nopt-out.authenticity"),
			manifest.ErrInvalid,
		},
		"a package's protection given up with a host": {
			with("[opt-out.tls-classical]", "[opt-out.authenticity]"), manifest.ErrInvalid,
		},
		"the opt-out that was":    {with("[opt-out.tls-classical]", "[opt-out.tls-pq]"), manifest.ErrInvalid},
		"a host with no reason":   {with(`"it offers no hybrid key exchange"`, `" "`), manifest.ErrInvalid},
		"a host that is a URL":    {with(`"example.org" =`, `"https://example.org" =`), manifest.ErrInvalid},
		"a host with a path":      {with(`"example.org" =`, `"example.org/fmt" =`), manifest.ErrInvalid},
		"a host in capitals":      {with(`"example.org" =`, `"Example.org" =`), manifest.ErrInvalid},
		"a host in other letters": {with(`"example.org" =`, `"exаmple.org" =`), manifest.ErrInvalid},
		"a host that is a port":   {with(`"example.org" =`, `":443" =`), manifest.ErrInvalid},
		"a host given up as text": {with("[opt-out.tls-classical]\n", "opt-out.tls-classical = \"all of them\"\n#"), manifest.ErrInvalid},
	} {
		t.Run(title, func(t *testing.T) {
			t.Parallel()

			if _, err := manifest.Parse([]byte(test.content)); !errors.Is(err, test.want) {
				t.Errorf("Parse = %v, want %v", err, test.want)
			}
		})
	}
}

func TestDecision(t *testing.T) {
	t.Parallel()

	reference := parse(t, valid).Tools["fmt"].Decision()

	for title, change := range map[string][2]string{
		"the version":           {`version = "v1.4.2"`, `version = "v1.4.3"`},
		"the source":            {"example.org/fmt/{version}", "example.org/other/{version}"},
		"how it unpacks":        {`unpack = "tar.gz"`, `unpack = "none"`},
		"a provided name":       {`"fmt-lsp" =`, `"fmtlsp" =`},
		"a provided path":       {"/bin/lsp", "/bin/server"},
		"a link accepted":       {`unpack = "tar.gz"`, "unpack = \"tar.gz\"\noutside-links = [\"dev/fd\"]"},
		"a publisher's name":    {`darwin = "macOS"`, `darwin = "mac"`},
		"an opt-out given up":   {`opt-out.authenticity = "not signed, no provenance"`, ""},
		"which name is renamed": {`names.arch = { amd64 = "x86_64" }`, `names.arch = { arm64 = "x86_64" }`},
	} {
		changed := parse(t, strings.Replace(valid, change[0], change[1], 1)).Tools["fmt"].Decision()
		if changed == reference {
			t.Errorf("changing %s left the decision unchanged", title)
		}
	}

	for title, change := range map[string][2]string{
		"an opt-out's reason": {"not signed, no provenance", "unsigned"},
		"the platforms":       {`"darwin/arm64", `, ""},
		"the environment":     {`MODE = "plain"`, `MODE = "other"`},
		"the order of keys":   {"names.os = { darwin = \"macOS\" }\nnames.arch = { amd64 = \"x86_64\" }", "names.arch = { amd64 = \"x86_64\" }\nnames.os = { darwin = \"macOS\" }"},
	} {
		changed := parse(t, strings.Replace(valid, change[0], change[1], 1)).Tools["fmt"].Decision()
		if changed != reference {
			t.Errorf("changing %s changed the decision", title)
		}
	}
}

func TestPaths(t *testing.T) {
	t.Parallel()

	project := filepath.Join(string(filepath.Separator)+"work", "project")
	want := []string{filepath.Join(project, ".build", "bin"), filepath.Join(project, "scripts")}

	if got := parse(t, valid).Paths(project); !slices.Equal(got, want) {
		t.Errorf("Paths = %v, want %v", got, want)
	}
}

func TestCheckHermetic(t *testing.T) {
	t.Parallel()

	requiring := parse(t, valid)

	for version, admitted := range map[string]bool{
		"v1.2.0":       true,
		"1.2.0":        true,
		"v1.2.1":       true,
		"v1.10.0":      true,
		"v2.0.0":       true,
		"v1.2.0+dirty": true,
		"v1.1.9":       false,
		"v0.9.9":       false,
		// A build made on the way to 1.2.0 is not 1.2.0 yet.
		"v1.2.0-0.20261201181431-93ee6f06224c": false,
		"v1.2.1-0.20261201181431-93ee6f06224c": true,
		"(devel)":                              false,
		"":                                     false,
	} {
		err := requiring.CheckHermetic(version)
		if admitted != (err == nil) || (err != nil && !errors.Is(err, manifest.ErrRequires)) {
			t.Errorf("a manifest that requires >= 1.2.0, read by %q: %v; want admitted %v", version, err, admitted)
		}
	}

	free := parse(t, strings.Replace(valid, `requires = { hermetic = ">= 1.2.0" }`, "", 1))
	if err := free.CheckHermetic("(devel)"); err != nil {
		t.Errorf("a manifest that requires nothing: %v", err)
	}
}

func TestArtifacts(t *testing.T) {
	t.Parallel()

	base := `schema = 1
platforms = ["linux/amd64"]
env = { CORPUS = "{path:corpus}/data", TOOL = "{path:fmt}" }

[tools.fmt]
source = "https://example.org/fmt-{version}.tar.gz"
version = "1.0.0"
unpack = "tar.gz"
provides = { fmt = "fmt" }
opt-out.authenticity = "unsigned"

[artifacts.corpus]
source = "https://example.org/{tag}/corpus-{version}.tar.zst"
version = "2026.10"
tag = "r{version}"
extract = true
opt-out.authenticity = "unsigned"

[artifacts.words]
source = "https://example.org/words.txt"
opt-out.authenticity = "unsigned"
`

	parsed, err := manifest.Parse([]byte(base))
	if err != nil {
		t.Fatal(err)
	}

	corpus, words := parsed.Artifacts["corpus"], parsed.Artifacts["words"]

	if corpus.Unpack != "tar.zst" || words.Unpack != "none" || len(corpus.Provides) != 0 {
		t.Errorf("corpus unpacks as %q, words as %q", corpus.Unpack, words.Unpack)
	}

	if got := corpus.Asset(parsed.Platforms[0]).URL; got != "https://example.org/r2026.10/corpus-2026.10.tar.zst" {
		t.Errorf("corpus is at %q", got)
	}

	if !slices.Equal(parsed.Referred(), []string{"corpus", "fmt"}) {
		t.Errorf("Referred = %v", parsed.Referred())
	}

	set := parsed.Environment(
		manifest.Roots{Project: "/project"},
		map[string]string{"corpus": "/store/c", "fmt": "/store/f"},
	)
	if set["CORPUS"] != "/store/c/data" || set["TOOL"] != "/store/f" {
		t.Errorf("Environment = %v", set)
	}

	for name, change := range map[string][2]string{
		"a reference to no package":         {`{path:fmt}`, `{path:absent}`},
		"a reference that is none":          {`{path:fmt}`, `{version:fmt}`},
		"an artifact named as a tool":       {`[artifacts.words]`, `[artifacts.fmt]`},
		"a version written and none given":  {`version = "2026.10"`, ``},
		"an archive hermetic does not read": {`corpus-{version}.tar.zst`, `corpus-{version}.7z`},
		"a platform in an artifact's name":  {`corpus-{version}.tar.zst`, `corpus-{os}.tar.zst`},
		"no decision on authenticity":       {"extract = true\nopt-out.authenticity = \"unsigned\"", "extract = true\nopt-out.authenticity = \" \""},
		"something to run":                  {`extract = true`, `provides = { run = "run" }`},
	} {
		if !strings.Contains(base, change[0]) {
			t.Fatalf("%s: the manifest has no %q", name, change[0])
		}

		if _, err := manifest.Parse(
			[]byte(strings.Replace(base, change[0], change[1], 1)),
		); !errors.Is(
			err,
			manifest.ErrInvalid,
		) {
			t.Errorf("%s: %v, want ErrInvalid", name, err)
		}
	}
}

// What a tool gives up for a platform is refused of an artifact for what it
// is: the refusal sends nobody to a platform's table, which an artifact has
// not.
func TestAnArtifactGivesNothingUpForAPlatform(t *testing.T) {
	t.Parallel()

	_, err := manifest.Parse([]byte(`schema = 1
platforms = ["linux/amd64"]

[artifacts.words]
source = "https://example.org/words.txt"
opt-out.authenticity = "unsigned"
opt-out.emulation = "built for one architecture"
`))
	if !errors.Is(err, manifest.ErrInvalid) {
		t.Fatalf("Parse: %v, want ErrInvalid", err)
	}

	if said := err.Error(); !strings.Contains(said, "artifacts.words: opt-out.emulation") ||
		!strings.Contains(said, "an artifact is never run") || strings.Contains(said, "platform.") {
		t.Errorf("the refusal: %s", said)
	}
}

func TestAToolIsNotForThePlatformsItExcludes(t *testing.T) {
	t.Parallel()

	const unpacked = `unpack = "tar.gz"`

	excluding := func(written string) string {
		return strings.Replace(valid, unpacked, unpacked+"\n"+written, 1)
	}

	everywhere := parse(t, valid)
	narrowed := parse(t, excluding(`exclude = { "darwin/arm64" = "no build", "windows/amd64" = "no build" }`))

	if got := everywhere.Tools["fmt"].For(everywhere.Platforms); len(got) != 2 {
		t.Errorf("a tool that excludes no platform is for %v; want the project's two", got)
	}

	linux := platformNamed(t, "linux/amd64")
	if got := narrowed.Tools["fmt"].For(narrowed.Platforms); len(got) != 1 || got[0] != linux {
		t.Errorf("a tool that excludes darwin/arm64 is for %v; want linux/amd64", got)
	}

	decided := narrowed.Tools["fmt"].Decision()
	if decided == everywhere.Tools["fmt"].Decision() {
		t.Error("excluding a platform left the tool's decision unchanged")
	}

	reworded := parse(t, excluding(`exclude = { "darwin/arm64" = "none yet", "windows/amd64" = "no build" }`))
	if reworded.Tools["fmt"].Decision() != decided {
		t.Error("rewording why a platform is excluded changed the tool's decision")
	}

	for title, written := range map[string]string{
		"every platform of the project": `exclude = { "darwin/arm64" = "no build", "linux/amd64" = "no build" }`,
		"no reason":                     `exclude = { "darwin/arm64" = " " }`,
		"not a platform":                `exclude = { darwin = "no build" }`,
		"a platform it describes":       `exclude = { "darwin/arm64" = "no build" }` + "\n" + `platform."darwin/arm64" = { unpack = "zip" }`,
	} {
		if _, err := manifest.Parse([]byte(excluding(written))); !errors.Is(err, manifest.ErrInvalid) {
			t.Errorf("%s: Parse = %v; want ErrInvalid", title, err)
		}
	}
}

// What a project settles for with a host is the project's, for every package:
// read with its port, and part of what is approved, its reason aside.
func TestAHostSettledFor(t *testing.T) {
	t.Parallel()

	settled := parse(t, valid+"\n[opt-out.tls-legacy]\n\"old.example.org:8443\" = \"it has nothing better\"\n")

	want := map[string]manifest.Host{
		"example.org":          {GivesUp: manifest.OptOutTLSClassical, Why: "it offers no hybrid key exchange"},
		"old.example.org:8443": {GivesUp: manifest.OptOutTLSLegacy, Why: "it has nothing better"},
	}
	if !maps.Equal(settled.Hosts, want) {
		t.Errorf("hosts = %v, want %v", settled.Hosts, want)
	}

	if given := settled.GivenUp(); given["example.org"] != manifest.OptOutTLSClassical || len(given) != 2 {
		t.Errorf("given up = %v", given)
	}

	reference := parse(t, valid)

	if settled.Decisions() == reference.Decisions() {
		t.Error("a host settled for decides the same as none")
	}

	lower := parse(t, strings.Replace(valid, "[opt-out.tls-classical]", "[opt-out.tls-legacy]", 1))
	if lower.Decisions() == reference.Decisions() {
		t.Error("a host held to another level decides the same")
	}

	reworded := parse(t, strings.Replace(valid, "it offers no hybrid key exchange", "nothing better there", 1))
	if reworded.Decisions() != reference.Decisions() {
		t.Error("a reason reworded decides something else")
	}

	// It is no part of which bytes a package is.
	if settled.Tools["fmt"].Decision() != parse(t, strings.Replace(valid, "[opt-out.tls-classical]\n\"example.org\" = \"it offers no hybrid key exchange\"\n", "", 1)).Tools["fmt"].Decision() {
		t.Error("a host settled for changed a tool's decision")
	}
}

// hermetic's forge credential does not pass by itself: a project whose recipes
// have hermetic reach a forge asks for it by name, like any variable.
func TestTheForgeCredentialIsPassedByName(t *testing.T) {
	t.Parallel()

	asked := parse(t, strings.Replace(valid, `["GITHUB_TOKEN"]`, `["GITHUB_TOKEN", "HERMETIC_GITHUB_TOKEN"]`, 1))
	if !slices.Equal(asked.PassEnv, []string{"GITHUB_TOKEN", "HERMETIC_GITHUB_TOKEN"}) {
		t.Errorf("pass-env = %v", asked.PassEnv)
	}

	if asked.Decisions() == parse(t, valid).Decisions() {
		t.Error("asking for the forge credential decides nothing more")
	}
}

// A tool that serves whoever types its name says why it runs unsealed. That
// is a decision of the manifest, whatever the reason is worded as, and
// nothing a lock was resolved for.
func TestAToolSaysWhyItRunsUnsealed(t *testing.T) {
	t.Parallel()

	const version = `version = "v1.4.2"`

	reference := parse(t, valid)
	open := parse(t, strings.Replace(valid, version, version+"\nunsealed = \"starts the caller's editor\"", 1))
	reworded := parse(t, strings.Replace(valid, version, version+"\nunsealed = \"starts an editor\"", 1))

	if reference.Tools["fmt"].Unsealed != "" {
		t.Errorf("a tool that says nothing is unsealed: %q", reference.Tools["fmt"].Unsealed)
	}

	if got := open.Tools["fmt"].Unsealed; got != "starts the caller's editor" {
		t.Errorf("Unsealed = %q", got)
	}

	if open.Decisions() == reference.Decisions() {
		t.Error("running unsealed is not among the manifest's decisions")
	}

	if reworded.Decisions() != open.Decisions() {
		t.Error("the reason a tool runs unsealed is among the manifest's decisions")
	}

	if open.Tools["fmt"].Decision() != reference.Tools["fmt"].Decision() {
		t.Error("running unsealed changes what a lock is resolved for")
	}

	const said = "unsealed = \"an artifact runs nothing\"\n"

	artifact := `
[artifacts.corpus]
source = "https://example.org/corpus/{version}/corpus.tar.gz"
version = "v1"
` + said + `opt-out.authenticity = "not signed"
`

	parse(t, valid+strings.Replace(artifact, said, "", 1))

	if _, err := manifest.Parse([]byte(valid + artifact)); !errors.Is(err, manifest.ErrInvalid) {
		t.Errorf("an artifact that says it runs unsealed: %v", err)
	}
}
