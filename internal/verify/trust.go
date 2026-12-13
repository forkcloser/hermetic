package verify

import (
	"context"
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

	"github.com/forkcloser/go-filesystem/flock"
	xos "github.com/forkcloser/go-xos"
)

const (
	trustDirectoryMode = 0o700
	trustLockMode      = 0o600
	trustLock          = "lock"
)

// Trust is where the sigstore trust root comes from: the keys of the authority
// that issues signing certificates, and of the logs.
type Trust struct {
	// Root, when set, is the trust root itself, as sigstore's trusted_root.json:
	// for a sigstore that is not the public one. Nothing is then refreshed.
	Root []byte
	// Dir keeps the public trust root between runs. It starts from the root of
	// trust built into hermetic.
	Dir string
	// Get reads what is at an https URL, up to limit bytes; what the server
	// does not have is [fs.ErrNotExist]. Unset, nothing is refreshed, and the
	// trust root is the one Dir holds.
	Get func(ctx context.Context, address string, limit int64) ([]byte, error)
}

// material is the trust root, refreshed when it can be.
func (t Trust) material(ctx context.Context) (root.TrustedMaterial, error) {
	if t.Root != nil {
		trusted, err := root.NewTrustedRootFromJSON(t.Root)
		if err != nil {
			return nil, fmt.Errorf("%w: %w", ErrTrust, err)
		}

		return trusted, nil
	}

	// Two hermetic at once would write the same files of Dir.
	done, err := t.lock()
	if err != nil {
		return nil, err
	}

	defer done()

	options := &tuf.Options{
		Root:              tuf.DefaultRoot(),
		CachePath:         t.Dir,
		RepositoryBaseURL: tuf.DefaultMirror,
		Fetcher:           fetcher{ctx: ctx, get: t.Get},
		Context:           ctx,
	}

	if t.Get == nil {
		options.ForceCache = true
	}

	trusted, err := root.FetchTrustedRootWithOptions(options)
	if err != nil {
		return nil, fmt.Errorf("%w: sigstore's, from %s: %w", ErrTrust, tuf.DefaultMirror, err)
	}

	return trusted, nil
}

func (t Trust) lock() (func(), error) {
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

	held, err := flock.Exclusive(path)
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
