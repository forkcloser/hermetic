package cli

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	xos "go.farcloser.world/xos"

	"github.com/forkcloser/hermetic/internal/digest"
	"github.com/forkcloser/hermetic/internal/drawn"
	"github.com/forkcloser/hermetic/internal/lockfile"
	"github.com/forkcloser/hermetic/internal/manifest"
	"github.com/forkcloser/hermetic/internal/platform"
	"github.com/forkcloser/hermetic/internal/prepare"
	"github.com/forkcloser/hermetic/internal/project"
	"github.com/forkcloser/hermetic/internal/root"
	"github.com/forkcloser/hermetic/internal/store"
)

// reportSchema is the shape of what the reporting commands write with --json. A
// change that breaks a reader of it is a new number.
const reportSchema = 1

// selfName is the name hermetic itself is run by in a sealed environment.
const selfName = manifest.SelfName

// ErrUnknown is the error for a tool or a name the project does not have.
var ErrUnknown = errors.New("not in this project")

// jsonFlag defines the flag every command that reports takes.
func jsonFlag(set *flag.FlagSet, asJSON *bool) {
	set.BoolVar(asJSON, "json", false, "report as JSON")
}

// write reports: as JSON when asked, as lines otherwise.
func (a App) write(asJSON bool, report any, lines ...string) error {
	if !asJSON {
		for _, line := range lines {
			fmt.Fprintln(a.Stdout, line)
		}

		return nil
	}

	encoder := json.NewEncoder(a.Stdout)
	encoder.SetIndent("", "  ")

	if err := encoder.Encode(report); err != nil {
		return fmt.Errorf("report: %w", err)
	}

	return nil
}

type rootReport struct {
	Schema int `json:"schema"`
	// Home is the one directory that holds the whole root, when there is one.
	Home   string `json:"home,omitempty"`
	Config string `json:"config"`
	Data   string `json:"data"`
	State  string `json:"state"`
	Cache  string `json:"cache"`
}

func (a App) root(arguments []string) error {
	asJSON := false

	rest, err := a.flags("root", arguments, func(set *flag.FlagSet) { jsonFlag(set, &asJSON) })
	if err != nil || len(rest) != 0 {
		return errUsage
	}

	settings, err := root.Read(a.Environ, a.Platform)
	if err != nil {
		return err
	}

	home, _ := settings.Root.Home()
	report := rootReport{
		Schema: reportSchema, Home: home,
		Config: settings.Root.Config(), Data: settings.Root.Data(),
		State: settings.Root.State(), Cache: settings.Root.Cache(),
	}

	return a.write(asJSON, report,
		drawn.Sprintf("config\t%s", report.Config), drawn.Sprintf("data\t%s", report.Data),
		drawn.Sprintf("state\t%s", report.State), drawn.Sprintf("cache\t%s", report.Cache))
}

// givenUp is a protection a tool's entry gives up, and the reason it states.
type givenUp struct {
	Protection string `json:"protection"`
	// Platform is the platform it is given up for, and absent for one given
	// up for every platform.
	Platform string `json:"platform,omitempty"`
	Reason   string `json:"reason"`
}

// what is the protection, and the platform it is given up for when it is
// one's alone.
func (g givenUp) what() string {
	return manifest.GivenUp{Protection: g.Protection, Platform: g.Platform}.String()
}

// summary is what list says of a tool, and what show starts with.
type summary struct {
	Name    string `json:"name"`
	Version string `json:"version"`
	// GivesUp is first: it is what a reader must not miss.
	GivesUp []givenUp `json:"givesUp"`
	// Evidence names what was verified to vouch for the tool beyond its digest,
	// when it was locked; Provenance, whether that says how it was built.
	Evidence   []string `json:"evidence"`
	Provenance bool     `json:"provenance"`
	// Trusts is whom the manifest says each piece of evidence must be from.
	Trusts []trusted `json:"trusts"`
	// Locked is whether the lock resolves what the manifest decides today.
	Locked bool `json:"locked"`
	// From is the manifest the project includes that the package is written
	// in, and empty for one of the project's own manifest.
	From string `json:"from,omitempty"`
	// Unsealed is why the tool's names, typed, run in the caller's environment,
	// and empty for a tool that runs sealed.
	Unsealed string `json:"unsealed,omitempty"`
}

// from says which manifest a package is written in, which is where an edit of
// it goes.
func (s summary) from(include string) summary {
	s.From = include

	return s
}

func summarise(name string, entry manifest.Tool, locked lockfile.Tool, platforms []platform.Platform) summary {
	said := summary{
		Name: name, Version: entry.Version, GivesUp: []givenUp{}, Evidence: []string{}, Trusts: []trusted{},
		Locked: locked.Resolves(entry, platforms), Unsealed: entry.Unsealed,
	}

	for _, each := range entry.GivenUp() {
		said.GivesUp = append(said.GivesUp, givenUp{
			Protection: each.Protection, Platform: each.Platform, Reason: each.Reason,
		})
	}

	// What the lock says was verified counts only for the decision it was
	// verified for.
	if said.Locked && len(locked.Evidence) > 0 {
		said.Evidence, said.Provenance = locked.Evidence, locked.Provenance
	}

	if who := entry.Authenticity.Attestation; who != nil {
		said.Trusts = append(said.Trusts, trust(manifest.EvidenceAttestation, *who, entry.Ref(who.Source)))
	}

	if signed := entry.Authenticity.Sigstore; signed != nil {
		said.Trusts = append(said.Trusts, trust(manifest.EvidenceSigstore, signed.Identity, entry.Ref(signed.Source)))
	}

	if signed := entry.Authenticity.Minisign; signed != nil {
		said.Trusts = append(said.Trusts, trusted{Evidence: manifest.EvidenceMinisign, Key: signed.Key})
	}

	if signed := entry.Authenticity.OpenPGP; signed != nil {
		said.Trusts = append(said.Trusts, trusted{Evidence: manifest.EvidenceOpenPGP, Key: signed.Fingerprint})
	}

	if signed := entry.Authenticity.CMS; signed != nil {
		vouched := trusted{
			Evidence: manifest.EvidenceCMS, Signer: signed.CommonName,
			Organization: signed.Organization, Root: signed.Fingerprint,
		}

		if signed.Timestamp != nil {
			vouched.TimestampRoot = signed.Timestamp.Fingerprint
		}

		said.Trusts = append(said.Trusts, vouched)
	}

	if from := entry.Authenticity.Release; from != nil {
		said.Trusts = append(said.Trusts, trusted{
			Evidence: manifest.EvidenceRelease, Signer: gitHubItself,
			Repository: from.Repository, RepositoryID: from.ID, OwnerID: from.OwnerID, Tag: entry.Release(),
		})
	}

	return said
}

// gitHubItself is who signs what GitHub states of a release.
const gitHubItself = "GitHub"

// trusted is whom one kind of evidence must be from.
type trusted struct {
	Evidence string `json:"evidence"`
	// Signer is the workflow that signs, or the account's subject; Issuer, who
	// vouches for an account.
	Signer string `json:"signer"`
	Issuer string `json:"issuer,omitempty"`
	// The source the workflow builds: its repository, GitHub's numbers for it
	// and its owner, and the ref.
	Repository   string `json:"repository,omitempty"`
	RepositoryID int64  `json:"repositoryId,omitempty"`
	OwnerID      int64  `json:"ownerId,omitempty"`
	Ref          string `json:"ref,omitempty"`
	// Tag is the release GitHub must state the file is of, when Signer is
	// GitHub itself.
	Tag     string `json:"tag,omitempty"`
	Runners string `json:"runners,omitempty"`
	// Key is the public key a signature must be by, for evidence that is a
	// key's and no workflow's or account's.
	Key string `json:"key,omitempty"`
	// Organization is whom a certificate's authority vouches for, with Signer
	// the name it gave it, and Root the fingerprint of the certificate pinned:
	// the authority's root, or one of its intermediates.
	Organization string `json:"organization,omitempty"`
	Root         string `json:"root,omitempty"`
	// TimestampRoot is the fingerprint of the certificate pinned of the
	// authority trusted to say when a certificate signed.
	TimestampRoot string `json:"timestampRoot,omitempty"`
}

func trust(kind string, who manifest.Identity, ref string) trusted {
	if who.Signer.Issuer != "" {
		return trusted{Evidence: kind, Signer: who.Signer.Subject, Issuer: who.Signer.Issuer}
	}

	return trusted{
		Evidence: kind, Signer: who.Signer.Workflow,
		Repository: who.Source.Repository, RepositoryID: who.Source.ID, OwnerID: who.Source.OwnerID,
		Ref: ref, Runners: who.Signer.Runners,
	}
}

func (t trusted) line() string {
	if t.Key != "" {
		return fmt.Sprintf("%s by the key %s", t.Evidence, t.Key)
	}

	if t.Root != "" {
		said := fmt.Sprintf("%s by the certificate of %s (%s), under the pinned certificate %s",
			t.Evidence, t.Signer, t.Organization, t.Root)

		if t.TimestampRoot != "" {
			said += ", dated by an authority under the pinned certificate " + t.TimestampRoot
		}

		return said
	}

	if t.Tag != "" {
		return fmt.Sprintf("%s %s of %s (id %d, owner %d), stated by %s",
			t.Evidence, t.Tag, t.Repository, t.RepositoryID, t.OwnerID, t.Signer)
	}

	if t.Issuer != "" {
		return fmt.Sprintf("%s by the account %s, vouched for by %s", t.Evidence, t.Signer, t.Issuer)
	}

	return fmt.Sprintf("%s by %s, building %s (id %d, owner %d) at %s, on %s runners",
		t.Evidence, t.Signer, t.Repository, t.RepositoryID, t.OwnerID, t.Ref, t.Runners)
}

// vouched says what vouches for the tool beyond its digest.
func (s summary) vouched() string {
	switch {
	case len(s.Evidence) == 0 && len(s.Trusts) > 0:
		// Evidence the manifest names vouches for nothing until a lock says it
		// was verified.
		return "vouched for by nothing verified yet"
	case len(s.Evidence) == 0:
		return "vouched for by its digest alone"
	case s.Provenance:
		return "vouched for by " + strings.Join(s.Evidence, ", ") + ", with provenance"
	default:
		return "vouched for by " + strings.Join(s.Evidence, ", ")
	}
}

// line is a tool in one line: what it gives up before what vouches for it.
func (s summary) line() string {
	fields := []string{s.Name, s.Version}

	if len(s.GivesUp) > 0 {
		protections := make([]string, len(s.GivesUp))
		for i, each := range s.GivesUp {
			protections[i] = each.what()
		}

		fields = append(fields, "gives up "+strings.Join(protections, ", "))
	} else {
		fields = append(fields, "gives up nothing")
	}

	fields = append(fields, s.vouched())

	if !s.Locked {
		fields = append(fields, "not locked")
	}

	if s.From != "" {
		fields = append(fields, "from "+s.From)
	}

	return strings.Join(fields, "\t")
}

// lockAsWritten is the project's lock whatever it was resolved for, and an empty
// one for a project that has none: reporting works on a stale project.
func lockAsWritten(of project.Project) (lockfile.Lock, error) {
	lock, err := of.LockAsWritten()
	if errors.Is(err, project.ErrNotLocked) {
		return lockfile.Lock{}, nil
	}

	return lock, err
}

type listReport struct {
	Schema    int       `json:"schema"`
	Tools     []summary `json:"tools"`
	Artifacts []summary `json:"artifacts"`
	// Host is the programs of this host the project runs by name.
	Host []hostProgram `json:"host"`
	// Settles is the hosts the project settles for less than the hybrid key
	// exchange with.
	Settles []settled `json:"settles"`
}

// settled is a host the project gives a protection of the exchange up with:
// every connection to it, for whatever package.
type settled struct {
	Host       string `json:"host"`
	Protection string `json:"protection"`
	Reason     string `json:"reason"`
}

func (s settled) line() string {
	return strings.Join([]string{s.Host, "a host", "gives up " + s.Protection}, "\t")
}

// hostProgram is a program of the host a project runs by name: nothing of it is
// fetched, locked or verified.
type hostProgram struct {
	Name string `json:"name"`
	File string `json:"file"`
	// Optional is whether a host may lack it, and Absent whether this one does.
	Optional bool `json:"optional,omitempty"`
	Absent   bool `json:"absent,omitempty"`
}

func (h hostProgram) line() string {
	whose := "the host's"

	switch {
	case h.Absent:
		whose = "not on this host, which may lack it"
	case h.Optional:
		whose = "the host's, which may lack it"
	}

	return strings.Join([]string{h.Name, h.File, whose, "vouched for by nothing"}, "\t")
}

// lacked reports whether a program of the host the manifest names is one this
// host may lack, and does.
func lacked(from manifest.Manifest, system, name string) bool {
	if !from.Optional[system][name] {
		return false
	}

	_, err := os.Stat(from.System[system][name])

	return errors.Is(err, fs.ErrNotExist)
}

// hosted is the file of a program of the host the manifest names, and empty
// for a name that is none, or one this host may lack and does.
func hosted(from manifest.Manifest, system, name string) string {
	if lacked(from, system, name) {
		return ""
	}

	return from.System[system][name]
}

func (a App) list(arguments []string) error {
	asJSON := false

	rest, err := a.flags("list", arguments, func(set *flag.FlagSet) { jsonFlag(set, &asJSON) })
	if err != nil || len(rest) != 0 {
		return errUsage
	}

	_, found, err := a.locate()
	if err != nil {
		return err
	}

	lock, err := lockAsWritten(found)
	if err != nil {
		return err
	}

	report := listReport{
		Schema:    reportSchema,
		Tools:     []summary{},
		Artifacts: []summary{},
		Host:      []hostProgram{},
		Settles:   []settled{},
	}

	var lines []string

	for _, name := range slices.Sorted(maps.Keys(found.Manifest.Tools)) {
		said := summarise(name, found.Manifest.Tools[name], lock.Tools[name],
			found.Manifest.Tools[name].For(found.Manifest.Platforms)).from(found.Manifest.From[name])
		report.Tools = append(report.Tools, said)
		lines = append(lines, said.line())
	}

	for _, name := range slices.Sorted(maps.Keys(found.Manifest.Artifacts)) {
		said := summarise(name, found.Manifest.Artifacts[name], asTool(lock.Artifacts[name]), nil).
			from(found.Manifest.From[name])
		report.Artifacts = append(report.Artifacts, said)
		lines = append(lines, said.line()+"\tartifact")
	}

	programs := found.Manifest.System[runtime.GOOS]

	for _, name := range slices.Sorted(maps.Keys(programs)) {
		said := hostProgram{
			Name: name, File: programs[name],
			Optional: found.Manifest.Optional[runtime.GOOS][name],
			Absent:   lacked(found.Manifest, runtime.GOOS, name),
		}
		report.Host = append(report.Host, said)
		lines = append(lines, said.line())
	}

	for _, host := range slices.Sorted(maps.Keys(found.Manifest.Hosts)) {
		said := settled{
			Host:       host,
			Protection: found.Manifest.Hosts[host].GivesUp,
			Reason:     found.Manifest.Hosts[host].Why,
		}
		report.Settles = append(report.Settles, said)
		lines = append(lines, said.line())
	}

	return a.write(asJSON, report, lines...)
}

type showReport struct {
	Schema    int             `json:"schema"`
	Tool      summary         `json:"tool"`
	Source    string          `json:"source"`
	Platforms []shownPlatform `json:"platforms"`
	// Artifact is whether this is a file the project uses and hermetic never
	// runs: the same one on every platform, shown as the one of [everyPlatform].
	Artifact bool `json:"artifact,omitempty"`
}

// everyPlatform is the platform an artifact's file is shown for.
const everyPlatform = "every platform"

// shownPlatform is what the lock records of a tool for one platform.
type shownPlatform struct {
	Platform string `json:"platform"`
	// Host is whether this is the platform of the system hermetic runs on.
	Host   bool   `json:"host"`
	URL    string `json:"url"`
	Digest string `json:"digest"`
	Size   int64  `json:"size"`
	Unpack string `json:"unpack"`
	Tree   string `json:"tree"`
	// Installed is whether this root's store holds the tree.
	Installed bool        `json:"installed"`
	Provides  []shownName `json:"provides"`
}

// shownName is a name a tool is run by.
type shownName struct {
	Name string `json:"name"`
	// Path is where the file is in the tool's tree.
	Path string `json:"path"`
	// Digest is the file's own, which is what to authorise it by: a path in the
	// store is an address. Known once the tool is installed.
	Digest string `json:"digest,omitempty"`
}

func (a App) show(arguments []string) error {
	asJSON := false

	rest, err := a.flags("show", arguments, func(set *flag.FlagSet) { jsonFlag(set, &asJSON) })
	if err != nil || len(rest) != 1 {
		return errUsage
	}

	opened, err := a.open(true)
	if err != nil {
		return err
	}

	name := rest[0]

	entry, artifact, found := opened.project.Manifest.Package(name)
	if !found {
		return fmt.Errorf("%w: %q (the project's tools and artifacts: %s)",
			ErrUnknown, name, strings.Join(opened.project.Manifest.Packages(), ", "))
	}

	lock, err := lockAsWritten(opened.project)
	if err != nil {
		return err
	}

	report := showReport{Schema: reportSchema, Source: entry.Source, Platforms: []shownPlatform{}, Artifact: artifact}

	if artifact {
		kept := lock.Artifacts[name]
		report.Tool = summarise(name, entry, asTool(kept), nil).from(opened.project.Manifest.From[name])

		if report.Tool.Locked {
			shown, err := opened.platform(everyPlatform, kept.Asset, true)
			if err != nil {
				return err
			}

			report.Platforms = append(report.Platforms, shown)
		}

		return a.write(asJSON, report, report.lines()...)
	}

	locked := lock.Tools[name]
	report.Tool = summarise(name, entry, locked, entry.For(opened.project.Manifest.Platforms)).
		from(opened.project.Manifest.From[name])

	// On a system hermetic has no name for, no platform is the host's.
	host, _ := platform.Host()

	for _, target := range sortedPlatforms(locked.Assets) {
		shown, err := opened.platform(target.String(), locked.Assets[target], target == host)
		if err != nil {
			return err
		}

		report.Platforms = append(report.Platforms, shown)
	}

	return a.write(asJSON, report, report.lines()...)
}

// asTool is what the lock records of an artifact, as it records it of a tool:
// everything but the file, which an artifact has one of.
func asTool(kept lockfile.Artifact) lockfile.Tool {
	return lockfile.Tool{
		Version: kept.Version, Decision: kept.Decision, Evidence: kept.Evidence, Provenance: kept.Provenance,
	}
}

func sortedPlatforms(assets map[platform.Platform]lockfile.Asset) []platform.Platform {
	return slices.SortedFunc(maps.Keys(assets), func(a, b platform.Platform) int {
		return strings.Compare(a.String(), b.String())
	})
}

// platform is what show says of one platform's file. The digests of the files it
// provides are read from the store, for the host's platform alone and when the
// store holds them.
func (s session) platform(target string, asset lockfile.Asset, host bool) (shownPlatform, error) {
	shown := shownPlatform{
		Platform: target, Host: host,
		URL: asset.URL, Digest: asset.Digest.String(), Size: asset.Size,
		Unpack: string(asset.Unpack), Tree: asset.Tree.String(), Provides: []shownName{},
	}

	_, held, err := s.store.Tree(asset.Tree)
	if err != nil {
		return shownPlatform{}, err
	}

	shown.Installed = held

	for _, name := range slices.Sorted(maps.Keys(asset.Provides)) {
		provided := shownName{Name: name, Path: asset.Provides[name]}

		if held && host {
			file, err := s.store.Executable(asset.Tree, provided.Path)
			if err != nil {
				return shownPlatform{}, err
			}

			named, err := digestOf(file)
			if err != nil {
				return shownPlatform{}, err
			}

			provided.Digest = named.String()
		}

		shown.Provides = append(shown.Provides, provided)
	}

	return shown, nil
}

func digestOf(file string) (digest.Digest, error) {
	opened, err := xos.Open(file) // #nosec G304 -- a file of the store, named by the lock.
	if err != nil {
		return digest.Digest{}, fmt.Errorf("hash %s: %w", file, err)
	}

	defer opened.Close() //nolint:errcheck // read only: nothing to lose at close.

	hashed := digest.NewHash()
	if _, err := io.Copy(hashed, opened); err != nil {
		return digest.Digest{}, fmt.Errorf("hash %s: %w", file, err)
	}

	return hashed.Digest(), nil
}

func (r showReport) lines() []string {
	lines := []string{r.Tool.Name + " " + r.Tool.Version, "source\t" + r.Source}

	if r.Tool.From != "" {
		lines = append(lines, "from\t"+r.Tool.From)
	}

	for _, each := range r.Tool.GivesUp {
		lines = append(lines, "gives up\t"+each.what()+": "+each.Reason)
	}

	if r.Tool.Unsealed != "" {
		lines = append(lines, "unsealed\t"+r.Tool.Unsealed)
	}

	lines = append(lines, strings.Replace(r.Tool.vouched(), "vouched for by ", "vouched for by\t", 1))

	for _, each := range r.Tool.Trusts {
		lines = append(lines, "trusts\t"+each.line())
	}

	if !r.Tool.Locked {
		lines = append(lines, "not locked\tto resolve it: hermetic lock")
	}

	for _, each := range r.Platforms {
		lines = append(lines, each.lines(r.Artifact)...)
	}

	return lines
}

// lines is what show prints of one platform's file: an artifact's is not said
// to be this host's, since nothing of it runs here.
func (p shownPlatform) lines(artifact bool) []string {
	title := p.Platform
	if p.Host && !artifact {
		title += " (this host)"
	}

	state := "not in the store"
	if p.Installed {
		state = "in the store"
	}

	lines := []string{
		title,
		"  url\t" + p.URL,
		"  digest\t" + p.Digest,
		fmt.Sprintf("  size\t%d", p.Size),
		"  unpack\t" + p.Unpack,
		"  tree\t" + p.Tree + "\t" + state,
	}

	for _, provided := range p.Provides {
		line := "  provides\t" + provided.Name + "\t" + provided.Path
		if provided.Digest != "" {
			line += "\t" + provided.Digest
		}

		lines = append(lines, line)
	}

	return lines
}

// hostAsset is what the lock records of a tool for this host, in a project made
// ready for it.
func (a App) hostAssets(ctx context.Context, opened session) (map[string]lockfile.Tool, platform.Platform, error) {
	if err := a.tools(ctx, opened); err != nil {
		return nil, platform.Platform{}, err
	}

	lock, err := opened.project.Lock()
	if err != nil {
		return nil, platform.Platform{}, err
	}

	host, err := platform.Host()
	if err != nil {
		return nil, platform.Platform{}, err
	}

	return lock.Tools, host, nil
}

// named is whose names a name is looked for among, as a typed name's are:
// the project's, and where there is no project, the global manifest's. With
// neither, there is no project here.
func (a App) named(offline bool) (session, error) {
	opened, err := a.open(offline)
	if a.global() || !errors.Is(err, project.ErrNone) {
		return opened, err
	}

	// A process that names its project is answered by that project alone, as
	// a name it types is ([App.outside]): where the directory it names is no
	// project, there is none.
	if settings, unread := root.Read(a.Environ, a.Platform); unread != nil || settings.Project != "" {
		return session{}, err
	}

	// From here the command is one on the global manifest, for whatever reads
	// which manifest it works on.
	a.chosen.global = true

	if global, none := a.open(offline); !errors.Is(none, project.ErrNoGlobal) {
		return global, none
	}

	a.chosen.global = false

	return session{}, err
}

type whichReport struct {
	Schema int    `json:"schema"`
	Name   string `json:"name"`
	// Tool and Version are the tool that provides the name; hermetic's own name
	// and a program of the host have neither.
	Tool    string `json:"tool,omitempty"`
	Version string `json:"version,omitempty"`
	Path    string `json:"path"`
}

func (a App) which(ctx context.Context, arguments []string) error {
	asJSON, offline := false, false

	rest, err := a.flags("which", arguments, func(set *flag.FlagSet) {
		jsonFlag(set, &asJSON)
		offlineFlag(set, &offline)
	})
	if err != nil || len(rest) != 1 {
		return errUsage
	}

	opened, err := a.named(offline)
	if err != nil {
		return err
	}

	tools, host, err := a.hostAssets(ctx, opened)
	if err != nil {
		return err
	}

	report := whichReport{Schema: reportSchema, Name: rest[0]}

	if report.Name == selfName && a.Executable != "" {
		report.Path = a.Executable

		return a.write(asJSON, report, report.Path)
	}

	from := opened.project.Manifest

	// Matched as a typed name is: a name the launcher runs in another case is
	// not one to call unknown here.
	report.Name, _ = spelled(names(from), report.Name)

	if file := hosted(from, host.OS(), report.Name); file != "" {
		report.Path = file

		return a.write(asJSON, report, report.Path)
	}

	// The name is the project's all the same, and is not looked for anywhere
	// else: not a name the project does not know.
	if file, named := from.System[host.OS()][report.Name]; named {
		return fmt.Errorf("%w: system.%s.%s, which a host may lack, is %s",
			prepare.ErrSystem, host.OS(), report.Name, file)
	}

	if report.Tool = provider(from, tools, host, report.Name); report.Tool == "" {
		return fmt.Errorf("%w: no tool provides the name %q", ErrUnknown, report.Name)
	}

	report.Version = tools[report.Tool].Version
	asset := tools[report.Tool].Assets[host]

	report.Path, err = opened.store.Executable(asset.Tree, asset.Provides[report.Name])
	if err != nil {
		return err
	}

	return a.write(asJSON, report, report.Path)
}

// provider is the tool of a lock that provides a name on a platform, and empty
// when none does.
func provider(from manifest.Manifest, tools map[string]lockfile.Tool, host platform.Platform, provided string) string {
	tool := ""

	for _, name := range slices.Sorted(maps.Keys(tools)) {
		if _, provides := tools[name].Assets[host].Provides[provided]; !provides {
			continue
		}

		// A name an include's tool provides too is the tool's whose entry
		// overrides that include.
		if include, included := from.From[name]; included && tool != "" && from.Tools[tool].Overrides == include {
			continue
		}

		tool = name
	}

	return tool
}

type pathReport struct {
	Schema  int    `json:"schema"`
	Tool    string `json:"tool"`
	Version string `json:"version"`
	Path    string `json:"path"`
}

func (a App) path(ctx context.Context, arguments []string) error {
	asJSON, offline := false, false

	rest, err := a.flags("path", arguments, func(set *flag.FlagSet) {
		jsonFlag(set, &asJSON)
		offlineFlag(set, &offline)
	})
	if err != nil || len(rest) != 1 {
		return errUsage
	}

	opened, err := a.open(offline)
	if err != nil {
		return err
	}

	if !known(opened.project, rest[0]) {
		return fmt.Errorf("%w: the package %q (the project's: %s)", ErrUnknown, rest[0],
			strings.Join(packages(opened.project), ", "))
	}

	if err = a.tools(ctx, opened); err != nil {
		return err
	}

	lock, err := opened.project.Lock()
	if err != nil {
		return err
	}

	host, err := platform.Host()
	if err != nil {
		return err
	}

	where, err := place(opened.store, lock, host, rest[0])
	if err != nil {
		return err
	}

	report := pathReport{
		Schema: reportSchema, Tool: rest[0],
		Version: lock.Tools[rest[0]].Version + lock.Artifacts[rest[0]].Version, Path: where,
	}

	return a.write(asJSON, report, report.Path)
}

// known reports whether a name is a tool's or an artifact's in the project.
func known(of project.Project, name string) bool {
	_, isTool := of.Manifest.Tools[name]
	_, isArtifact := of.Manifest.Artifacts[name]

	return isTool || isArtifact
}

// packages is the names of the project's tools and artifacts, in order.
func packages(of project.Project) []string {
	names := slices.AppendSeq(slices.Collect(maps.Keys(of.Manifest.Tools)), maps.Keys(of.Manifest.Artifacts))
	slices.Sort(names)

	return names
}

// place is where a package the store holds is, for a host: the directory a
// tool or an extracted artifact is unpacked in, and the file itself of an
// artifact kept as it is.
func place(held *store.Store, lock lockfile.Lock, host platform.Platform, name string) (string, error) {
	asset, published := lock.Tools[name].Assets[host]

	kept, isArtifact := lock.Artifacts[name]
	if isArtifact {
		asset, published = kept.Asset, true
	}

	if !published {
		return "", fmt.Errorf("%w: %s is not published for %s", ErrUnknown, name, host)
	}

	tree, found, err := held.Tree(asset.Tree)
	if err != nil {
		return "", err
	}

	if !found {
		return "", fmt.Errorf("%w: %s is not in the store", ErrUnknown, name)
	}

	if isArtifact && asset.Unpack == store.FormatNone {
		file, err := lockfile.FileName(asset.URL)
		if err != nil {
			return "", err
		}

		return filepath.Join(tree, file), nil
	}

	return tree, nil
}

// shownLocation is one directory the manifest names for its tools to write to.
type shownLocation struct {
	Name string `json:"name"`
	// Written is the directory as the manifest writes it, and Directory where
	// that is for this project in this root.
	Written   string `json:"written"`
	Directory string `json:"directory"`
}

type locationsReport struct {
	Schema    int             `json:"schema"`
	Locations []shownLocation `json:"locations"`
}

// locations lists the directories the manifest names for its tools to write
// to: what a sandbox lets a project's commands write. It makes none.
func (a App) locations(arguments []string) error {
	asJSON := false

	rest, err := a.flags("locations", arguments, func(set *flag.FlagSet) { jsonFlag(set, &asJSON) })
	if err != nil || len(rest) != 0 {
		return errUsage
	}

	settings, found, err := a.locate()
	if err != nil {
		return err
	}

	places := found.Manifest.Places(roots(session{settings: settings, project: found}))
	report := locationsReport{Schema: reportSchema, Locations: []shownLocation{}}
	lines := make([]string, 0, len(places))

	for _, name := range slices.Sorted(maps.Keys(places)) {
		report.Locations = append(report.Locations, shownLocation{
			Name: name, Written: found.Manifest.Locations[name], Directory: places[name].Dir(),
		})
		lines = append(lines, drawn.Sprintf("%s\t%s", name, places[name].Dir()))
	}

	return a.write(asJSON, report, lines...)
}
