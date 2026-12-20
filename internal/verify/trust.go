package verify

import (
	"context"
	_ "embed"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"github.com/sigstore/sigstore-go/pkg/root"
	"github.com/sigstore/sigstore-go/pkg/tuf"
	"github.com/theupdateframework/go-tuf/v2/metadata"
	"go.farcloser.world/filesystem/flock"
	xos "go.farcloser.world/xos"
)

const (
	trustDirectoryMode = 0o700
	trustLockMode      = 0o600
	trustLock          = "lock"
)

// gitHubRoot is the root of trust of GitHub's own sigstore, the third version of
// it, from which its repository leads to the current one.
//
//go:embed github-root.json
var gitHubRoot []byte

// gitHubMirror is where GitHub publishes the trust root of its own sigstore.
const gitHubMirror = "https://tuf-repo.github.com"

// authority is a sigstore: whose it is, the root of trust built in for it, and
// where its trust root is published.
type authority struct {
	whose, mirror string
	root          []byte
}

// Trust is where the trust roots come from: the keys of the authorities that
// issue signing certificates, of the logs, and of who dates a signature.
type Trust struct {
	// Root, when set, is the trust root itself, as sigstore's trusted_root.json:
	// for a sigstore that is not the public one. Nothing is then refreshed.
	Root []byte
	// GitHub, when set, is the trust root of GitHub's own sigstore, which
	// signs what GitHub itself states, in the same form. Nothing is then
	// refreshed.
	GitHub []byte
	// Dir keeps the trust roots between runs. Each starts from the root of
	// trust built into hermetic.
	Dir string
	// Get reads what is at an https URL, up to limit bytes; what the server
	// does not have is [fs.ErrNotExist]. Unset, nothing is refreshed, and the
	// trust root is the one Dir holds.
	Get func(ctx context.Context, address string, limit int64) ([]byte, error)
}

// public is the trust root of the public sigstore, refreshed when it can be.
func (t Trust) public(ctx context.Context) (root.TrustedMaterial, error) {
	return t.material(ctx, t.Root, authority{whose: "sigstore's", mirror: tuf.DefaultMirror, root: tuf.DefaultRoot()})
}

// gitHub is the trust root of GitHub's own sigstore, refreshed when it can be.
func (t Trust) gitHub(ctx context.Context) (root.TrustedMaterial, error) {
	return t.material(ctx, t.GitHub, authority{whose: "GitHub's", mirror: gitHubMirror, root: gitHubRoot})
}

// material is an authority's trust root: the one given, or the one its
// repository publishes.
func (t Trust) material(ctx context.Context, given []byte, from authority) (root.TrustedMaterial, error) {
	if given != nil {
		trusted, err := root.NewTrustedRootFromJSON(given)
		if err != nil {
			return nil, fmt.Errorf("%w: %w", ErrTrust, err)
		}

		return trusted, nil
	}

	// Two hermetic at once would write the same files of Dir.
	done, err := t.lock(ctx)
	if err != nil {
		return nil, err
	}

	defer done()

	options := &tuf.Options{
		Root:              from.root,
		CachePath:         t.Dir,
		RepositoryBaseURL: from.mirror,
		Fetcher:           fetcher{ctx: ctx, get: t.Get},
		Context:           ctx,
	}

	if t.Get == nil {
		options.ForceCache = true
	}

	trusted, err := root.FetchTrustedRootWithOptions(options)
	if err != nil {
		return nil, fmt.Errorf("%w: %s, from %s: %w", ErrTrust, from.whose, from.mirror, err)
	}

	return trusted, nil
}

func (t Trust) lock(ctx context.Context) (func(), error) {
	path := filepath.Join(t.Dir, trustLock)

	err := os.MkdirAll(t.Dir, trustDirectoryMode)
	if err == nil {
		var file *os.File

		// #nosec G304 -- a path under hermetic's root, of hermetic's own making.
		if file, err = xos.OpenFile(path, os.O_RDONLY|os.O_CREATE, trustLockMode); err == nil {
			err = file.Close()
		}
	}

	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrTrust, err)
	}

	held, err := flock.Exclusive(ctx, path)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrTrust, err)
	}

	return func() {
		_ = held.Unlock()
	}, nil
}

// fetcher is how the TUF client reads its repository: through the one door.
type fetcher struct {
	//nolint:containedctx // the TUF client's interface takes none, and a call outlives no command.
	ctx context.Context
	get func(ctx context.Context, address string, limit int64) ([]byte, error)
}

// DownloadFile reads a file of the repository. The TUF client tells a file the
// repository does not have, which ends a search, from a failure, by the type of
// the error.
func (f fetcher) DownloadFile(address string, limit int64, _ time.Duration) ([]byte, error) {
	if f.get == nil {
		return nil, &metadata.ErrDownload{Msg: "offline: " + address + " was needed"}
	}

	content, err := f.get(f.ctx, address, limit)

	switch {
	case errors.Is(err, fs.ErrNotExist):
		return nil, &metadata.ErrDownloadHTTP{StatusCode: http.StatusNotFound, URL: address}
	case err != nil:
		return nil, &metadata.ErrDownload{Msg: err.Error()}
	default:
		return content, nil
	}
}
