package cli_test

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"go.farcloser.world/trust/minisign/minisigntest"

	"github.com/forkcloser/hermetic/internal/cli"
	"github.com/forkcloser/hermetic/internal/machine/machinetest"
	"github.com/forkcloser/hermetic/internal/platform"
	"github.com/forkcloser/hermetic/internal/releasetest"
)

const unsigned = "authenticity=a test's file, signed by nobody"

// servedRig is a project with no tool, and a publisher that lists nothing: it
// serves greet 1.2.0 as an archive for the host and for another platform, each
// named as publishers do and not as hermetic does, and a corpus. It returns
// the address of the host's archive, and its content.
func servedRig(t *testing.T) (rigged rig, address string, archive []byte) {
	t.Helper()

	rigged, _ = unaddedRig(t)

	host, err := platform.Host()
	if err != nil {
		t.Fatal(err)
	}

	spelt := map[string]string{
		"darwin": "macOS", "linux": "Linux", "windows": "Windows", "amd64": "x86_64", "arm64": "aarch64",
	}

	for _, target := range []platform.Platform{host, other(t, host)} {
		file := "/dl/v1.2.0/greet_1.2.0_" + spelt[target.OS()] + "_" + spelt[target.Arch()] + ".tar.gz"
		content := releasetest.TarGz(t, releasetest.File{
			Name:       "greet-1.2.0/bin/greet" + exe(target),
			Body:       program(t, target, "#!/bin/sh\necho greet 1.2.0\n"),
			Executable: true,
		})
		rigged.publisher.Set(file, content)

		if target == host {
			address, archive = rigged.publisher.URL+file, content
		}
	}

	rigged.publisher.Set("/data/corpus-2026.10.tar.gz", releasetest.TarGz(t,
		releasetest.File{Name: "corpus/a.txt", Body: "first"},
		releasetest.File{Name: "corpus/run", Body: "#!/bin/sh\n", Executable: true}))

	return rigged, address, archive
}

func TestAddTakesAToolFromTheAddressOfItsFile(t *testing.T) {
	t.Parallel()

	rigged, address, _ := servedRig(t)

	added := rigged.hermetic(rigged.environ(), "add", address, "--version", "1.2.0", "--opt-out", unsigned)
	if added.status != 0 {
		t.Fatalf("add: %+v", added)
	}

	// The file of the other platform was found beside the one given, and the
	// entry names both by one address.
	written := rigged.manifestText()
	for _, line := range []string{
		"[tools.greet]\n",
		`source = "` + rigged.publisher.URL + `/dl/v{version}/greet_{version}_{os}_{arch}.tar.gz"` + "\n",
		`version = "1.2.0"` + "\n",
		`provides = { greet = "greet-{version}/bin/greet` + placed() + `" }` + "\n",
	} {
		if !strings.Contains(written, line) {
			t.Errorf("the manifest has no %q:\n%s", line, written)
		}
	}

	if !strings.Contains(added.stdout, "greet 1.2.0\n") || !strings.Contains(added.stdout, "provides  greet\n") {
		t.Errorf("add said %q", added.stdout)
	}

	if ran := rigged.child(rigged.environ(), "exec", "--", "greet"); ran.status != 0 || ran.stdout != "greet 1.2.0\n" {
		t.Errorf("greet: %+v", ran)
	}

	if locked := rigged.read(
		filepath.Join(rigged.project, ".hermetic", "hermetic.lock"),
	); strings.Count(
		locked,
		"greet_1.2.0_",
	) != 2 {
		t.Errorf("the lock does not hold the file of both platforms:\n%s", locked)
	}
}

// The file of macOS is found beside one whose name is all in lower case: a
// publisher writes "macOS" as Apple does beside "linux".
func TestAddAtAnAddressInLowerCaseFindsTheFileOfMacOS(t *testing.T) {
	t.Parallel()

	host, err := platform.Host()
	if err != nil {
		t.Fatal(err)
	}

	if systems := []string{host.OS(), other(t, host).OS()}; !slices.Contains(systems, "darwin") ||
		!slices.Contains(systems, "linux") {
		t.Skip("the rig's project is for the host and one other platform: macOS and Linux are not both among them")
	}

	rigged, _ := unaddedRig(t)

	added := rigged.hermetic(rigged.environ(), "add",
		rigged.publisher.URL+"/"+greetRepository+"/releases/download/v1.0.0/greet_1.0.0_linux_x86_64.tar.gz",
		"--version", "1.0.0", "--opt-out", unsigned)
	if added.status != 0 {
		t.Fatalf("add: %+v", added)
	}

	locked := rigged.read(filepath.Join(rigged.project, ".hermetic", "hermetic.lock"))
	for _, file := range []string{"greet_1.0.0_linux_x86_64.tar.gz", "greet_1.0.0_macOS_arm64.tar.gz"} {
		if !strings.Contains(locked, file) {
			t.Errorf("the lock does not hold %s:\n%s", file, locked)
		}
	}
}

func TestAddHoldsAFileAtAnAddressToTheEvidenceNamed(t *testing.T) {
	t.Parallel()

	rigged, address, archive := servedRig(t)
	publisher, stranger := minisigntest.New(t), minisigntest.New(t)

	// One platform's file is signed: the other is not asked for.
	host, err := platform.Host()
	if err != nil {
		t.Fatal(err)
	}

	rigged.publisher.Set(strings.TrimPrefix(address, rigged.publisher.URL)+".minisig", publisher.Sign(archive))

	arguments := []string{
		"add", address, "--version", "1.2.0", "--exclude", other(t, host).String() + "=not signed",
		"--minisign-signature", address + ".minisig", "--minisign-key",
	}

	refused := rigged.hermetic(rigged.environ(), append(arguments, stranger.Key())...)
	if refused.status != cli.ExitUnverified || strings.Contains(rigged.manifestText(), "greet") {
		t.Errorf("add under another's key: %+v\n%s", refused, rigged.manifestText())
	}

	if added := rigged.hermetic(rigged.environ(), append(arguments, publisher.Key())...); added.status != 0 ||
		!strings.Contains(added.stdout, "minisign  verified") {
		t.Fatalf("add: %+v", added)
	}

	// The signature follows the file, whatever the platform.
	if written := rigged.manifestText(); !strings.Contains(written, `signature = "{url}.minisig"`+"\n") {
		t.Errorf("the manifest does not name the signature by the file's address:\n%s", written)
	}

	if listed := rigged.must("list"); !strings.Contains(listed, "vouched for by minisign") {
		t.Errorf("list: %q", listed)
	}
}

func TestAddTakesAnArtifactFromItsAddress(t *testing.T) {
	t.Parallel()

	rigged, _, _ := servedRig(t)
	address := rigged.publisher.URL + "/data/corpus-2026.10.tar.gz"

	rigged.must("add", address, "--artifact", "--name", "corpus", "--version", "2026.10", "--opt-out", unsigned)
	rigged.must("add", address, "--artifact", "--name", "unpacked", "--extract", "--opt-out", unsigned)

	written := rigged.manifestText()
	for _, entry := range []string{
		"[artifacts.corpus]\nsource = \"" + rigged.publisher.URL + "/data/corpus-{version}.tar.gz\"\n" +
			"version = \"2026.10\"\nopt-out.authenticity",
		"[artifacts.unpacked]\nsource = \"" + address + "\"\nextract = true\nopt-out.authenticity",
	} {
		if !strings.Contains(written, entry) {
			t.Errorf("the manifest has no %q:\n%s", entry, written)
		}
	}

	// One is the file, the other its tree; neither gives the project a name.
	kept := strings.TrimSpace(rigged.must("path", "corpus"))
	if held, err := os.Stat(kept); err != nil || held.IsDir() || !strings.HasSuffix(kept, "corpus-2026.10.tar.gz") {
		t.Errorf("path corpus is %s: %v", kept, err)
	}

	tree := strings.TrimSpace(rigged.must("path", "unpacked"))
	if read, err := os.ReadFile(tree + "/corpus/a.txt"); err != nil || string(read) != "first" {
		t.Errorf("path unpacked is %s, where corpus/a.txt holds %q, %v", tree, read, err)
	}

	if ran := rigged.hermetic(rigged.environ(), "exec", "--", "run"); ran.status != cli.ExitNotFound {
		t.Errorf("a program of an artifact ran: %+v", ran)
	}
}

// A file of a release of GitHub, added by its address, is described as the
// repository's releases are: by the tag, which the entry says. An entry that
// wrote "v{version}" where the tag is, and said no tag, has no release GitHub
// knows, and takes "v1.1.0" for a version.
func TestAddAtTheAddressOfAReleasesFileSaysItsTag(t *testing.T) {
	t.Parallel()

	rigged, _ := unaddedRig(t)

	host, err := platform.Host()
	if err != nil {
		t.Fatal(err)
	}

	spelt := map[string]string{
		"darwin": "macOS", "linux": "linux", "windows": "windows", "amd64": "x86_64", "arm64": "arm64",
	}
	release := rigged.publisher.URL + "/" + greetRepository + "/releases/download/"
	file := "greet_1.0.0_" + spelt[host.OS()] + "_" + spelt[host.Arch()] + ".tar.gz"

	rigged.must("add", release+"v1.0.0/"+file, "--version", "1.0.0", "--opt-out", unsigned)
	rigged.must("add", release+"v1.0.0/"+file, "--artifact", "--name", "bundle", "--version", "1.0.0",
		"--opt-out", unsigned)

	// A file beside the release's, vouched for by a signature that is not
	// named after it.
	signer := minisigntest.New(t)
	extra := releasetest.TarGz(t, releasetest.File{Name: "extra/a.txt", Body: "more"})
	rigged.publisher.Set("/"+greetRepository+"/releases/download/v1.0.0/extra-1.0.0.tar.gz", extra)
	rigged.publisher.Set("/"+greetRepository+"/releases/download/v1.0.0/extra.minisig", signer.Sign(extra))

	rigged.must("add", release+"v1.0.0/extra-1.0.0.tar.gz", "--artifact", "--name", "extra", "--version", "1.0.0",
		"--minisign-signature", release+"v1.0.0/extra.minisig", "--minisign-key", signer.Key())

	written := rigged.manifestText()
	for _, lines := range []string{
		"[tools.greet]\nsource = \"" + release + "{tag}/greet_{version}_{os}_{arch}.tar.gz\"\n" +
			"version = \"1.0.0\"\ntag = \"v{version}\"\n",
		"[artifacts.bundle]\nsource = \"" + release + "{tag}/" + strings.Replace(file, "1.0.0", "{version}", 1) +
			"\"\nversion = \"1.0.0\"\ntag = \"v{version}\"\n",
		"[artifacts.extra]\nsource = \"" + release + "{tag}/extra-{version}.tar.gz\"\n" +
			"version = \"1.0.0\"\ntag = \"v{version}\"\n",
		`signature = "` + release + `{tag}/extra.minisig"` + "\n",
	} {
		if !strings.Contains(written, lines) {
			t.Errorf("the manifest has no %q:\n%s", lines, written)
		}
	}

	// The releases GitHub lists are this entry's, each by its version.
	ran := rigged.hermetic(rigged.environ(), "update", "greet")
	if ran.status != 0 || ran.stdout != "greet 1.0.0 → 1.1.0\n" {
		t.Fatalf("update: %+v", ran)
	}

	if greeted := rigged.child(rigged.environ(), "exec", "--", "greet"); greeted.stdout != "greet 1.1.0\n" {
		t.Errorf("greet: %+v", greeted)
	}

	if named := rigged.hermetic(rigged.environ(), "update", "greet@1.2.0"); named.status != 0 {
		t.Errorf("update greet@1.2.0: %+v", named)
	}

	if ran = rigged.hermetic(rigged.environ(), "update", "bundle"); ran.status != 0 ||
		ran.stdout != "bundle 1.0.0 → 1.1.0\n" {
		t.Errorf("update bundle: %+v", ran)
	}
}

// A tag an entry's tag line cannot say is left in the source as the address
// writes it: the tool is added, and run.
func TestAddAtTheAddressOfAReleasesFileLeavesATagNoEntryCanSay(t *testing.T) {
	t.Parallel()

	host, err := platform.Host()
	if err != nil {
		t.Fatal(err)
	}

	for _, tag := range []string{"probe@1.0.0", "v1.0.0!", "v=1.0.0", "(1.0.0)", "v1.0.0,x", "_1.0.0"} {
		t.Run(tag, func(t *testing.T) {
			t.Parallel()

			rigged, _ := unaddedRig(t)

			file := "probe_1.0.0_" + host.OS() + "_" + host.Arch() + ".tar.gz"
			rigged.publisher.Set("/"+greetRepository+"/releases/download/"+tag+"/"+file, releasetest.TarGz(t,
				releasetest.File{
					Name: "bin/probe" + exe(host), Body: program(t, host, "#!/bin/sh\necho probed\n"), Executable: true,
				}))

			release := rigged.publisher.URL + "/" + greetRepository + "/releases/download/"

			rigged.must("add", release+tag+"/"+file, "--version", "1.0.0",
				"--exclude", other(t, host).String()+"=no build", "--opt-out", unsigned)

			written := rigged.manifestText()
			if !strings.Contains(written, `source = "`+release+strings.Replace(tag, "1.0.0", "{version}", 1)+
				"/probe_{version}_") || strings.Contains(written, "\ntag = ") {
				t.Errorf("the manifest:\n%s", written)
			}

			if ran := rigged.child(
				rigged.environ(),
				"exec",
				"--",
				"probe",
			); ran.status != 0 ||
				ran.stdout != "probed\n" {
				t.Errorf("probe: %+v", ran)
			}
		})
	}
}

// A file named for a platform whose program was built for another machine is
// refused by add itself, which writes nothing: not by a later command.
func TestAddRefusesAProgramBuiltForAnotherMachineUntilEmulationIsGivenUp(t *testing.T) {
	t.Parallel()

	rigged, written := unaddedRig(t)

	host, err := platform.Host()
	if err != nil {
		t.Fatal(err)
	}

	another := "amd64"
	if host.Arch() == another {
		another = "arm64"
	}

	file := "/dl/v1.2.0/tool_1.2.0_" + host.OS() + "_" + host.Arch() + ".tar.gz"
	rigged.publisher.Set(file, releasetest.TarGz(t, releasetest.File{
		Name:       "bin/tool" + exe(host),
		Body:       string(machinetest.Program(t, host.OS(), another)),
		Executable: true,
	}))

	added := rigged.hermetic(rigged.environ(), "add", rigged.publisher.URL+file, "--version", "1.2.0",
		"--exclude", other(t, host).String()+"=no build", "--opt-out", unsigned)
	if added.status != cli.ExitFailure ||
		!strings.Contains(
			added.stderr,
			"is a program built for "+host.OS()+"/"+another+", and "+host.String()+" runs",
		) {
		t.Errorf("add: %+v", added)
	}

	if now := rigged.manifestText(); now != written {
		t.Errorf("a refused add changed the manifest:\n%s", now)
	}

	if _, err := os.Stat(filepath.Join(rigged.project, ".hermetic", "hermetic.lock")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("a refused add left a lock: %v", err)
	}

	// The refusal says what takes it: emulation given up for that platform,
	// and for no other, with a reason.
	gives := "emulation@" + host.String()
	if !strings.Contains(added.stderr, "--opt-out "+gives+`="<why>"`) {
		t.Errorf("the refusal does not say how the program is taken: %s", added.stderr)
	}

	args := []string{
		"add", rigged.publisher.URL + file, "--version", "1.2.0",
		"--exclude", other(t, host).String() + "=no build", "--opt-out", unsigned, "--opt-out",
	}

	for title, bad := range map[string]string{
		"for no platform":                    "emulation=built for one",
		"for no reason":                      gives + "=",
		"for a platform that is none":        "emulation@beos/arm64=built for one",
		"for a platform the tool is not for": "emulation@" + other(t, host).String() + "=built for one",
		"what a platform cannot give up":     "authenticity@" + host.String() + "=built for one",
	} {
		if got := rigged.hermetic(rigged.environ(), append(slices.Clone(args), bad)...); got.status != cli.ExitUsage {
			t.Errorf("--opt-out %s, %s: %+v", bad, title, got)
		}
	}

	if now := rigged.manifestText(); now != written {
		t.Errorf("a refused add changed the manifest:\n%s", now)
	}

	taken := rigged.hermetic(rigged.environ(), append(slices.Clone(args), gives+"=built for one architecture")...)
	if taken.status != 0 ||
		!strings.Contains(taken.stdout, "gives up  emulation on "+host.String()+": built for one architecture\n") {
		t.Fatalf("add, emulation given up: %+v", taken)
	}

	table := "[tools.tool.platform.\"" + host.String() + "\"]\nopt-out.emulation = \"built for one architecture\"\n"
	if now := rigged.manifestText(); !strings.Contains(now, table) {
		t.Errorf("the manifest has no %q:\n%s", table, now)
	}

	// What is given up is said wherever a tool's opt-outs are.
	for _, command := range [][]string{{"list"}, {"show", "tool"}} {
		if said := rigged.must(command...); !strings.Contains(said, "emulation on "+host.String()) {
			t.Errorf("%v does not say that emulation is given up:\n%s", command, said)
		}
	}

	strict := rigged.hermetic(rigged.environ(), "verify", "--no-opt-outs")
	if strict.status != cli.ExitUnverified ||
		!strings.Contains(strict.stderr, "tool gives up emulation on "+host.String()+": built for one architecture") {
		t.Errorf("verify --no-opt-outs: %+v", strict)
	}
}

func TestAddAtAnAddressRefusesWhatNobodyDecided(t *testing.T) {
	t.Parallel()

	rigged, address, _ := servedRig(t)
	written := rigged.manifestText()

	for name, args := range map[string][]string{
		"nothing vouching, and nothing given up": {"add", address, "--version", "1.2.0"},
		"a tool with no version":                 {"add", address, "--opt-out", unsigned},
		"a version the address does not write":   {"add", address, "--version", "3.0.0", "--opt-out", unsigned},
		"an artifact with no name":               {"add", address, "--artifact", "--opt-out", unsigned},
		"a tool extracted":                       {"add", address, "--version", "1.2.0", "--extract", "--opt-out", unsigned},
		"a signer":                               {"add", address, "--version", "1.2.0", "--signer", "a/b/c", "--opt-out", unsigned},
		"an address with a query":                {"add", address + "?token=1", "--version", "1.2.0", "--opt-out", unsigned},
		"a repository with a version flag":       {"add", greetRepository, "--version", "1.2.0", "--opt-out", unsigned},
	} {
		if got := rigged.hermetic(rigged.environ(), args...); got.status != cli.ExitUsage {
			t.Errorf("%s: %+v", name, got)
		}
	}

	// A platform the publisher serves no file for is said, with the way out.
	rigged.publisher.Set("/alone/tool_1.2.0_"+strings.ToLower(hostNamed(t))+".tar.gz", releasetest.TarGz(t,
		releasetest.File{Name: "bin/tool", Body: "#!/bin/sh\n", Executable: true}))

	alone := rigged.hermetic(rigged.environ(), "add",
		rigged.publisher.URL+"/alone/tool_1.2.0_"+strings.ToLower(hostNamed(t))+".tar.gz",
		"--version", "1.2.0", "--opt-out", unsigned)
	if alone.status != cli.ExitFailure || !strings.Contains(alone.stderr, "--exclude") {
		t.Errorf("a tool with no file for a platform: %+v", alone)
	}

	if now := rigged.manifestText(); now != written {
		t.Errorf("a refused add changed the manifest:\n%s", now)
	}
}

// hostNamed is the host as a file's name says it: its system and architecture.
func hostNamed(t *testing.T) string {
	t.Helper()

	host, err := platform.Host()
	if err != nil {
		t.Fatal(err)
	}

	return host.OS() + "_" + host.Arch()
}
