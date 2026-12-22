package verify

import (
	"context"
	_ "embed"
	"fmt"
	"net/http"
	"path/filepath"
	"sync"
	"time"

	"go.farcloser.world/trust/sigstore"
	"go.farcloser.world/trust/tuf"
)

// The roots of trust built in: sigstore's public one, and the third version of
// GitHub's own. Each repository leads from its root to the current one.
var (
	//go:embed sigstore-root.json
	publicRoot []byte
	//go:embed github-root.json
	gitHubRoot []byte
)

// Where each sigstore publishes its trust root, and the file it is.
const (
	publicMirror = "https://tuf-repo-cdn.sigstore.dev"
	gitHubMirror = "https://tuf-repo.github.com"
	trustedRoot  = "trusted_root.json"
)

// authority is a sigstore: whose it is, the root of trust built in for it,
// where its trust root is published, and what a signature under it comes with.
type authority struct {
	whose, mirror string
	root          []byte
	needs         sigstore.Proof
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
	// Client reads the repositories the trust roots are published in. Unset,
	// nothing is refreshed, and a trust root is the one Dir holds.
	Client *http.Client
	// Now is the time what a repository publishes is held to; the clock's when
	// nil.
	Now func() time.Time
}

// public is the public sigstore, its trust root refreshed when it can be. A
// signature under it is logged, as is its certificate, and dated.
func (t Trust) public(ctx context.Context) (sigstore.Authority, error) {
	return t.authority(ctx, t.Root, authority{
		whose: "sigstore's", mirror: publicMirror, root: publicRoot,
		needs: sigstore.Proof{CertificateLogs: 1, Logs: 1, Times: 1},
	})
}

// gitHub is GitHub's own sigstore, its trust root refreshed when it can be. It
// keeps no log: an authority it trusts dates a signature.
func (t Trust) gitHub(ctx context.Context) (sigstore.Authority, error) {
	return t.authority(ctx, t.GitHub, authority{
		whose: "GitHub's", mirror: gitHubMirror, root: gitHubRoot,
		needs: sigstore.Proof{Timestamps: 1},
	})
}

// authority is a sigstore under its trust root: the one given, or the one its
// repository publishes.
func (t Trust) authority(ctx context.Context, given []byte, from authority) (sigstore.Authority, error) {
	if given == nil {
		repository, err := tuf.ParseRepository(from.root, from.mirror)
		if err != nil {
			return sigstore.Authority{}, fmt.Errorf("%w: %s: %w", ErrTrust, from.whose, err)
		}

		now := time.Now
		if t.Now != nil {
			now = t.Now
		}

		// A repository's directory is its own: what one keeps, another is held to.
		kept := tuf.Source{Dir: filepath.Join(t.Dir, filepath.Base(from.mirror)), Client: t.Client}

		if given, err = repository.Target(ctx, trustedRoot, kept, now()); err != nil {
			return sigstore.Authority{}, fmt.Errorf("%w: %s, from %s: %w", ErrTrust, from.whose, from.mirror, err)
		}
	}

	parsed, err := sigstore.ParseAuthority(given, from.needs)
	if err != nil {
		return sigstore.Authority{}, fmt.Errorf("%w: %s: %w", ErrTrust, from.whose, err)
	}

	return parsed, nil
}

// loaded is a sigstore, had once for all the evidence a Verifier verifies.
type loaded struct {
	once   sync.Once
	held   sigstore.Authority
	failed error
}

func (l *loaded) get(load func() (sigstore.Authority, error)) (sigstore.Authority, error) {
	l.once.Do(func() { l.held, l.failed = load() })

	return l.held, l.failed
}
