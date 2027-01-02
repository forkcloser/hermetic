package resolve

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/forkcloser/hermetic/internal/describe"
	"github.com/forkcloser/hermetic/internal/digest"
	"github.com/forkcloser/hermetic/internal/fetch"
	"github.com/forkcloser/hermetic/internal/github"
	"github.com/forkcloser/hermetic/internal/lockfile"
	"github.com/forkcloser/hermetic/internal/manifest"
	"github.com/forkcloser/hermetic/internal/platform"
	"github.com/forkcloser/hermetic/internal/store"
	"github.com/forkcloser/hermetic/internal/verify"
	"github.com/forkcloser/hermetic/internal/version"
)

// ErrUndecided is the error for a tool that cannot be added before its owner
// decides something: the error names what, and the flag that decides it.
var ErrUndecided = errors.New("a decision is needed")

const (
	windowsOS      = "windows"
	exeSuffix      = ".exe"
	exePlaceholder = "{exe}"
	tagPlaceholder = "{tag}"
	urlPlaceholder = "{url}"
)

// Wanted is a tool to add, as its owner asks for it.
type Wanted struct {
	// Repository is where it is released, owner/repository on GitHub.
	Repository string
	// Name is the tool's name in the project: what a release whose file is the
	// program itself is run by, since such a file is named after its platform.
	Name string
	// Version is the one to take; empty, it is the latest for general use
	// that Cooldown allows.
	Version  string
	Cooldown time.Duration
	// Signer is a signing workflow the owner trusts although it is not in
	// Repository, as owner/repository/path.
	Signer string
	// Ref is the git ref the owner says releases are built from, as a manifest
	// writes it, when it is not the release's own tag: a publisher that
	// releases from a branch.
	Ref string
	// OptOut is the protections given up, each with its reason.
	OptOut map[string]string
	// Platforms is what the tool is described for.
	Platforms []platform.Platform
}

// Added is a tool described from what its publisher released.
type Added struct {
	// Tool is its entry.
	Tool manifest.Tool
	// Source is the repository, as GitHub knows it.
	Source github.Described
	// Published is the version taken and since when.
	Published Published
	// Waiting is a later version the cooldown holds back, or nil.
	Waiting *Published
	// Signers is who signed each kind of evidence found, by kind.
	Signers map[string]string
	// Unnamed is, for each platform whose file's name says no architecture,
	// that file: the release's other names said it is every architecture's,
	// and nothing in its own name that it is this platform's.
	Unnamed map[platform.Platform]string
}

// Describe writes the entry of a tool from a release of its repository: the
// version, how its files are named for each platform, what each provides once
// unpacked, and the evidence the publisher offers with whom it is from. It
// fetches the file of every platform, and unpacks one only once the evidence
// found holds for it, or the owner gave authenticity up. What it cannot decide alone is
// [ErrUndecided]; a release it cannot read is [ErrDescription].
func (r Resolver) Describe(ctx context.Context, wanted Wanted) (Added, error) {
	source, err := r.GitHub.Describe(ctx, wanted.Repository)
	if err != nil {
		return Added{}, err
	}

	if source.Name != wanted.Repository {
		return Added{}, fmt.Errorf("%w: GitHub knows %s as %s today; add it by that name",
			ErrUndecided, wanted.Repository, source.Name)
	}

	chosen, err := r.release(ctx, wanted)
	if err != nil {
		return Added{}, err
	}

	release, taken, waiting := chosen.release, chosen.taken, chosen.waiting

	recognised, err := describe.Recognise(taken.Version, release.Tag, release.Files, wanted.Platforms)
	if err != nil {
		return Added{}, fmt.Errorf("%w: %s %s: %w; a tool that is not for a platform of the project is added"+
			" without it: --exclude <platform>=\"<why>\"",
			ErrDescription, wanted.Repository, release.Tag, err)
	}

	entry := r.entry(wanted, taken.Version, release.Tag, recognised)

	blobs, err := r.fetched(ctx, entry, wanted.Platforms)
	if err != nil {
		return Added{}, err
	}

	files := make([]string, len(wanted.Platforms))
	for i, target := range wanted.Platforms {
		files[i] = recognised.Files[target]
	}

	offered := offer{
		source: source, version: taken.Version, tag: release.Tag, released: release.Files,
		files: files, first: wanted.Platforms[0], blob: blobs[0], signer: wanted.Signer,
		ref: wanted.Ref,
		download: func(file string) string {
			return r.GitHub.Download(
				source.Name,
				holderOf(release.Tag),
				describe.Template(file, taken.Version, release.Tag),
			)
		},
	}

	signers, err := r.evidence(ctx, &entry, offered)
	if err != nil {
		return Added{}, err
	}

	if err = r.provides(ctx, &entry, release.Tag, wanted, blobs); err != nil {
		return Added{}, err
	}

	unnamed := make(map[platform.Platform]string, len(recognised.Unnamed))
	for _, target := range recognised.Unnamed {
		unnamed[target] = recognised.Files[target]
	}

	return Added{
		Tool: entry, Source: source, Published: taken, Waiting: waiting, Signers: signers, Unnamed: unnamed,
	}, nil
}

// found is the release to add: the version it is, and a later one the cooldown
// holds back, when there is one.
type found struct {
	release github.Release
	taken   Published
	waiting *Published
}

// release finds the release to add: the one of the version named, or the latest
// for general use that the cooldown allows.
func (r Resolver) release(ctx context.Context, wanted Wanted) (found, error) {
	releases, err := r.GitHub.Releases(ctx, wanted.Repository)
	if err != nil {
		return found{}, err
	}

	if wanted.Version != "" {
		for _, each := range releases {
			if _, written := splitTag(each.Tag); written == wanted.Version || each.Tag == wanted.Version {
				return found{release: each, taken: Published{Version: written, Since: each.Since}}, nil
			}
		}

		return found{}, fmt.Errorf("%w: %s has released no %s", ErrDescription, wanted.Repository, wanted.Version)
	}

	latest, waiting := r.newest(releases, wanted.Cooldown)

	switch {
	case latest == nil && waiting != nil:
		return found{}, fmt.Errorf(
			"%w: the one release of %s for general use, %s, was published %s ago, inside the cooldown of %s; "+
				"to take it: name it, %s@%s",
			ErrFreshness, wanted.Repository, waiting.Version, Period(r.Age(waiting.Since)),
			Period(wanted.Cooldown), wanted.Repository, waiting.Version,
		)
	case latest == nil:
		return found{}, fmt.Errorf(
			"%w: %s has no release for general use whose tag is a version; name one: %s@<version>",
			ErrDescription, wanted.Repository, wanted.Repository,
		)
	}

	_, written := splitTag(latest.Tag)

	return found{release: *latest, taken: Published{Version: written, Since: latest.Since}, waiting: waiting}, nil
}

// newest is, among releases, the latest for general use that is past a
// cooldown, and a later one that is inside it, when there is one.
func (r Resolver) newest(releases []github.Release, cooldown time.Duration) (*github.Release, *Published) {
	var (
		taken        *github.Release
		waiting      *Published
		best, behind version.Version
		now          = r.now()
	)

	for _, each := range releases {
		_, written := splitTag(each.Tag)

		parsed, ordered := version.Parse(written)
		// With no version to go by, nothing says which words are the
		// project's: numbers alone are ordered.
		if !ordered || !parsed.Plain() || each.Prerelease || !parsed.Stable() {
			continue
		}

		switch young := now.Sub(each.Since) < cooldown; {
		case !young && (taken == nil || parsed.Compare(best) > 0):
			taken, best = &each, parsed
		case young && (waiting == nil || parsed.Compare(behind) > 0):
			waiting, behind = &Published{Version: written, Since: each.Since}, parsed
		}
	}

	if taken != nil && waiting != nil && behind.Compare(best) <= 0 {
		waiting = nil
	}

	return taken, waiting
}

// splitTag reads a tag as what a publisher puts before a version, and the
// version: "v1.2.3", "jq-1.8.2", "go1.27.4". A tag with no digit is its own
// version.
func splitTag(tag string) (prefix, written string) {
	at := strings.IndexAny(tag, "0123456789")
	if at < 0 {
		return "", tag
	}

	return tag[:at], tag[at:]
}

// holderOf is how a manifest writes the tag of a release in an address: as the
// version when the two are the same.
func holderOf(tag string) string {
	if prefix, _ := splitTag(tag); prefix != "" {
		return tagPlaceholder
	}

	return "{version}"
}

// entry is the tool's entry as the names of the release's files describe it,
// with nothing it provides yet.
func (r Resolver) entry(wanted Wanted, written, tag string, recognised describe.Description) manifest.Tool {
	holder := holderOf(tag)

	entry := manifest.Tool{
		Version: written, Unpack: recognised.Unpack, Ext: recognised.Ext,
		OS: recognised.OS, Arch: recognised.Arch, OptOut: wanted.OptOut,
		Platform: map[platform.Platform]manifest.Override{},
	}

	if prefix, _ := splitTag(tag); prefix != "" {
		entry.Tag = prefix + "{version}"
	}

	entry.Source = r.GitHub.Download(wanted.Repository, holder, recognised.Source)

	for target, differs := range recognised.Differs {
		entry.Platform[target] = manifest.Override{
			Source: r.GitHub.Download(wanted.Repository, holder, differs.Source), Unpack: differs.Unpack,
		}
	}

	return entry
}

// fetched gets the file of every platform into the store, unpacking none, and
// returns the files' digests in the order of the platforms.
func (r Resolver) fetched(
	ctx context.Context,
	entry manifest.Tool,
	platforms []platform.Platform,
) ([]digest.Digest, error) {
	blobs := make([]digest.Digest, 0, len(platforms))

	for _, target := range platforms {
		address := entry.Asset(target).URL
		r.Report(fmt.Sprintf("reading %s (%s)", address, target))

		blob, err := r.held(ctx, address)
		if err != nil {
			return nil, fmt.Errorf("%s (%s): %w", address, target, err)
		}

		blobs = append(blobs, blob)
	}

	return blobs, nil
}

// provides unpacks the file of every platform, held in the store as blobs in
// the order of the platforms, and writes in the entry what each provides: the
// programs it holds, by their names. A file is unpacked once the evidence the
// entry names holds for it; an entry that names none has given it up.
func (r Resolver) provides(
	ctx context.Context,
	entry *manifest.Tool,
	tag string,
	wanted Wanted,
	blobs []digest.Digest,
) error {
	platforms := wanted.Platforms
	programs := make(map[platform.Platform]map[string]string, len(platforms))

	for index, target := range platforms {
		described := entry.Asset(target)

		found, err := r.programs(ctx, *entry, target, blobs[index])
		if err != nil {
			return fmt.Errorf("%s (%s): %w", described.URL, target, err)
		}

		// A file that is the program is named after its platform, and run by
		// the tool's name.
		if described.Unpack == string(store.FormatNone) && wanted.Name != "" {
			for _, where := range found {
				found = map[string]string{wanted.Name: where}
			}
		}

		programs[target] = found
	}

	withWindows := slices.ContainsFunc(platforms, func(target platform.Platform) bool {
		return target.OS() == windowsOS
	})

	// The first platform says how the paths are written; a platform they do
	// not fit says its own.
	first := platforms[0]
	entry.Provides = map[string]string{}

	for name, where := range programs[first] {
		entry.Provides[name] = templated(where, *entry, tag, first, withWindows)
	}

	for _, target := range platforms[1:] {
		if maps.Equal(entry.Asset(target).Provides, programs[target]) {
			continue
		}

		differs := entry.Platform[target]
		differs.Provides = map[string]string{}

		for name, where := range programs[target] {
			differs.Provides[name] = describe.Template(where, entry.Version, tag)
		}

		entry.Platform[target] = differs
	}

	return nil
}

// programs authenticates one platform's file, held in the store as blob,
// unpacks it, and returns the programs it holds, each under the name it is run
// by.
func (r Resolver) programs(
	ctx context.Context,
	entry manifest.Tool,
	target platform.Platform,
	blob digest.Digest,
) (map[string]string, error) {
	described := entry.Asset(target)

	file, err := lockfile.FileName(described.URL)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrDescription, err)
	}

	if _, err = r.authenticate(ctx, entry, target, file, blob); err != nil {
		return nil, err
	}

	tree, err := r.Store.Unpack(ctx, blob, store.Format(described.Unpack), file)
	if err != nil {
		return nil, err
	}

	all, err := r.Store.Programs(tree, target.OS())
	if err != nil {
		return nil, err
	}

	// A tool that keeps its programs in bin keeps there the ones it is run by,
	// and elsewhere those it runs itself.
	inBin := slices.DeleteFunc(slices.Clone(all), func(where string) bool {
		return path.Base(path.Dir(where)) != "bin"
	})
	if len(inBin) > 0 {
		all = inBin
	}

	if len(all) == 0 {
		return nil, fmt.Errorf("%w: it holds no program", ErrDescription)
	}

	named := make(map[string]string, len(all))

	for _, where := range all {
		name := path.Base(where)
		if target.OS() == windowsOS {
			name = name[:len(name)-len(path.Ext(name))]
		}

		if other, twice := named[name]; twice {
			return nil, fmt.Errorf(
				"%w: it holds two programs named %s, %s and %s; its entry is written by hand",
				ErrDescription, name, other, where,
			)
		}

		named[name] = where
	}

	return named, nil
}

// templated is a path in one platform's tree with what varies by release and by
// platform replaced by placeholders.
func templated(where string, entry manifest.Tool, tag string, target platform.Platform, withWindows bool) string {
	if target.OS() == windowsOS {
		if cut, ok := strings.CutSuffix(where, exeSuffix); ok {
			where = cut + exePlaceholder
		}
	} else if withWindows {
		where += exePlaceholder
	}

	system, architecture := target.OS(), target.Arch()

	if theirs, renamed := entry.OS[system]; renamed {
		system = theirs
	}

	if theirs, renamed := entry.Arch[architecture]; renamed {
		architecture = theirs
	}

	// The version first: a spelling may hold digits a version holds too.
	where = describe.Template(where, entry.Version, tag)

	return strings.NewReplacer(system, "{os}", architecture, "{arch}").Replace(where)
}

// offer is a release, as the evidence for its files is looked for.
type offer struct {
	source       github.Described
	version, tag string
	// released is the names of the release's files; files those of the tool,
	// by platform; first the first platform, and blob the digest of its file.
	released, files []string
	first           platform.Platform
	blob            digest.Digest
	signer          string
	// ref is the ref the owner named, or empty for the release's tag.
	ref string
	// download is where a file of the release is, as a manifest writes it.
	download func(file string) string
}

// bundleSuffixes are what a sigstore bundle's name adds to the name of what it
// signs.
func bundleSuffixes() []string {
	return []string{".sigstore.json", ".sigstore"}
}

// evidence finds what the publisher offers for a release's files, writes it in
// the entry with whom it is from, and returns who signed each kind.
//
// Whom it is from is the repository the owner named, and never what the
// evidence says of itself: a signature that holds from another repository, ref
// or kind of signer is refused, and a signing workflow outside the repository
// is trusted only when the owner names it.
func (r Resolver) evidence(ctx context.Context, entry *manifest.Tool, offered offer) (map[string]string, error) {
	signers := map[string]string{}

	if err := r.stated(ctx, entry, offered, signers); err != nil {
		return nil, err
	}

	bundle, checksums, served := offered.served()
	if served {
		entry.Authenticity.Sigstore = &manifest.Sigstore{Bundle: bundle, Checksums: checksums}

		who, err := r.signer(ctx, *entry, offered)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", manifest.EvidenceSigstore, err)
		}

		entry.Authenticity.Sigstore.Identity, signers[manifest.EvidenceSigstore] = who, who.Signer.Workflow
	}

	_, optedOut := entry.OptOut[manifest.OptOutAuthenticity]

	switch {
	case len(signers) == 0 && !optedOut:
		return nil, fmt.Errorf(
			"%w: %s %s offers no evidence hermetic verifies, neither an attestation GitHub holds, nor "+
				"GitHub's word for an immutable release, nor a sigstore bundle among its files; "+
				"to add the tool on its digest alone: --opt-out %s=\"<why>\"",
			ErrUndecided, offered.source.Name, offered.tag, manifest.OptOutAuthenticity,
		)
	case len(signers) > 0 && optedOut:
		return nil, fmt.Errorf("%w: %s %s offers evidence (%s), and --opt-out %s gives it up; drop the flag",
			ErrUndecided, offered.source.Name, offered.tag,
			strings.Join(slices.Sorted(maps.Keys(signers)), ", "), manifest.OptOutAuthenticity)
	}

	return signers, nil
}

// gitHubItself is who signs what GitHub states of a release.
const gitHubItself = "GitHub itself"

// stated reads what GitHub holds for the file of a release being added, and
// writes in the entry what it finds there. GitHub keeps its own word for a
// release with what the repository's workflows attested, and each is read as
// what it is: its word that the file is of this release, and, among the rest,
// the first a workflow attested that holds and that the owner's repository
// accounts for. A statement of another release, one that holds the same file,
// says nothing of this one and is neither.
//
// Each is read and judged before the next is asked for: a file may have many.
func (r Resolver) stated(ctx context.Context, entry *manifest.Tool, offered offer, signers map[string]string) error {
	var (
		attested bool
		others   int
		refused  []error
	)

	for bundle, err := range r.GitHub.Attestations(ctx, offered.source.Name, offered.blob) {
		if errors.Is(err, github.ErrNone) {
			return nil
		}

		if err != nil {
			return err
		}

		itsWord, err := r.gitHubs(ctx, bundle, entry, offered, signers)
		if err != nil {
			return fmt.Errorf("%s: %w", manifest.EvidenceRelease, err)
		}

		if itsWord {
			continue
		}

		others++

		if attested {
			continue
		}

		who, err := r.attester(ctx, bundle, offered)
		if err != nil {
			refused = append(refused, err)

			continue
		}

		attested = true
		entry.Authenticity.Attestation, signers[manifest.EvidenceAttestation] = &who, who.Signer.Workflow
	}

	if others > 0 && !attested {
		return fmt.Errorf("%s: of the %d GitHub holds for %s, none is accepted: %w",
			manifest.EvidenceAttestation, others, offered.blob, errors.Join(refused...))
	}

	return nil
}

// gitHubs reports whether a bundle GitHub holds for a file is GitHub's own word
// of a release, and writes it in the entry when the release is the one added.
func (r Resolver) gitHubs(
	ctx context.Context,
	bundle []byte,
	entry *manifest.Tool,
	offered offer,
	signers map[string]string,
) (bool, error) {
	release, err := r.Verify.Released(ctx, bundle, offered.blob)

	switch {
	case errors.Is(err, verify.ErrTrust) || fetch.Failed(err):
		// Without GitHub's trust root, one that is none or one that was not
		// read, nothing tells its word from a workflow's: read as a
		// workflow's, its word would be evidence left out of the entry, or
		// refused as evidence that does not hold.
		return false, err
	case err != nil:
		return false, nil //nolint:nilerr // a bundle that is not GitHub's word is whatever else it may be.
	}

	if release.Of(offered.source.Name, offered.source.ID, offered.source.OwnerID, offered.tag) == nil {
		entry.Authenticity.Release = &manifest.Released{
			Repository: offered.source.Name, ID: offered.source.ID, OwnerID: offered.source.OwnerID,
		}
		signers[manifest.EvidenceRelease] = gitHubItself
	}

	return true, nil
}

// served finds a sigstore bundle among a release's files: one beside each of
// the tool's files, or one over a file of checksums. It returns where they are,
// as a manifest writes it.
func (o offer) served() (bundle, checksums string, found bool) {
	for _, suffix := range bundleSuffixes() {
		if !slices.ContainsFunc(o.files, func(file string) bool { return !slices.Contains(o.released, file+suffix) }) {
			return urlPlaceholder + suffix, "", true
		}
	}

	for _, list := range slices.Sorted(slices.Values(o.released)) {
		lower := strings.ToLower(list)
		if !strings.Contains(lower, "checksum") && !strings.Contains(lower, "sha256") {
			continue
		}

		for _, suffix := range bundleSuffixes() {
			if slices.Contains(o.released, list+suffix) {
				return o.download(list + suffix), o.download(list), true
			}
		}
	}

	return "", "", false
}

// attester is who an attestation GitHub holds for a file is from, when it holds
// and the owner's repository accounts for it.
func (r Resolver) attester(ctx context.Context, bundle []byte, offered offer) (manifest.Identity, error) {
	holder, err := r.Verify.Signed(ctx, bundle, offered.blob)
	if err != nil {
		return manifest.Identity{}, err
	}

	return offered.identity(holder)
}

// signer is who the bundle the entry names is from.
func (r Resolver) signer(ctx context.Context, entry manifest.Tool, offered offer) (manifest.Identity, error) {
	// One platform tells: the entry's bundle is found the same way for each,
	// and writing the lock verifies every one.
	bundleAddress, checksumsAddress := entry.Signed(offered.first)

	bundle, covered, err := r.covered(
		ctx,
		bundleAddress,
		checksumsAddress,
		offered.files[0],
		offered.blob,
	)
	if err != nil {
		return manifest.Identity{}, err
	}

	holder, err := r.Verify.Signed(ctx, bundle, covered)
	if err != nil {
		return manifest.Identity{}, err
	}

	return offered.identity(holder)
}

// identity is the identity a manifest pins for a signature that holds, when
// the owner's repository accounts for its holder; otherwise the error says who
// signed, and what would accept it.
func (o offer) identity(holder verify.Holder) (manifest.Identity, error) {
	written, built := "refs/tags/"+tagPlaceholder, "refs/tags/"+o.tag
	if o.ref != "" {
		written = o.ref
		built = strings.NewReplacer(tagPlaceholder, o.tag, "{version}", o.version).Replace(o.ref)
	}

	// A release made before its repository was renamed is signed under the
	// former name, which is then the one the entry pins.
	source := holder.Named(
		verify.Source{Repository: o.source.Name, ID: o.source.ID, OwnerID: o.source.OwnerID, Ref: built},
	)

	err := holder.Accounts(source, o.signer)

	switch {
	case errors.Is(err, verify.ErrOutsider):
		return manifest.Identity{}, fmt.Errorf("%w: %w; to trust it: --signer %s", ErrUndecided, err, holder.Workflow)
	case err != nil && o.ref == "" && holder.Ref != built && holder.Accounts(withRef(source, holder.Ref), holder.Workflow) == nil:
		// Everything but the ref is the repository's: a publisher that releases
		// from a branch, which the owner may know it does.
		return manifest.Identity{}, fmt.Errorf("%w: %w; to trust what is built from that ref: --ref %s",
			ErrUndecided, err, holder.Ref)
	case err != nil:
		return manifest.Identity{}, fmt.Errorf("%w: %w; an entry that trusts it is written by hand", ErrUndecided, err)
	}

	return manifest.Identity{
		Source: manifest.Source{
			Repository: source.Repository,
			ID:         o.source.ID,
			OwnerID:    o.source.OwnerID,
			Ref:        written,
		},
		Signer: manifest.Signer{Workflow: holder.Workflow, Runners: manifest.RunnersHosted},
	}, nil
}

func withRef(source verify.Source, ref string) verify.Source {
	source.Ref = ref

	return source
}
