// Package fetch is hermetic's one door to the network: nothing else opens a
// connection.
//
// Every connection is HTTPS, at one of three of xhttp's levels. Unless told
// otherwise it is TLS 1.3 with a post-quantum hybrid key exchange, and a host
// that offers less is refused. A request for a package whose manifest entry
// settles for less by name is made at the level it names, and no other request
// is: [Classical] or [Legacy]. A redirect is followed only to another https URL.
package fetch

import (
	"context"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"time"

	xhttp "go.farcloser.world/xhttp"
	"go.farcloser.world/xhttp/retry"
)

var (
	// ErrOffline is the error for any request while offline.
	ErrOffline = errors.New("offline")
	// ErrTransport is the error for a request that could not be made under the
	// transport's rules.
	ErrTransport = errors.New("transport refused")
	// ErrStatus is the error for a request the server did not answer with the
	// content. One the server says it does not have is [fs.ErrNotExist] as well.
	ErrStatus = errors.New("unexpected status")
	// ErrLimited is the error for a request the host refused because the caller
	// has asked it too much for now. It is an [ErrStatus].
	ErrLimited = fmt.Errorf("%w: the host's limit is reached", ErrStatus)
	// ErrTooLong is the error for content longer than its reader accepts.
	ErrTooLong = errors.New("content too long")
	// ErrCredential is the error for a token, or the host it is for, that no
	// request could carry.
	ErrCredential = errors.New("not a credential")
)

// Level is what a connection accepts of TLS. The zero value is the strictest,
// and each one after it gives something up.
type Level int

const (
	// Hybrid is TLS 1.3 with a post-quantum hybrid key exchange, and no other.
	Hybrid Level = iota
	// Classical is TLS 1.3 with, as well, an exchange on the curve P-384 or
	// P-521 alone: what is agreed so is read by a quantum computer, whenever
	// there is one.
	Classical
	// Legacy is TLS as Go defaults it: 1.2, and every key exchange Go has, the
	// curves of 256 bits included.
	Legacy
)

// String is the level's name, as the protection a package gives up writes it
// after "tls-".
func (l Level) String() string {
	switch l {
	case Classical:
		return "classical"
	case Legacy:
		return "legacy"
	case Hybrid:
		return "hybrid"
	default:
		return "unknown"
	}
}

// LevelOf is the level a package's hosts are held to, from the protections its
// entry gives up: the weakest it names, and [Hybrid] when it names none.
func LevelOf(givenUp map[string]string) Level {
	for _, level := range []Level{Legacy, Classical} {
		if _, named := givenUp["tls-"+level.String()]; named {
			return level
		}
	}

	return Hybrid
}

const https = "https"

// Options is how a [Client] is made.
type Options struct {
	// Offline makes every request fail with [ErrOffline].
	Offline bool
	// Roots is the certificate authorities trusted, the system's when nil.
	Roots *x509.CertPool
	// Credentials maps a host to the token hermetic presents to it, and to no
	// other host.
	Credentials map[string]string
}

// Client makes requests. [New] makes one; it is safe for use by several
// goroutines.
type Client struct {
	offline bool
	// known is the hosts a credential is presented to.
	known map[string]bool
	// levels has one client for each [Level], in their order.
	levels [3]*http.Client
}

// New returns a client. A credential no request could carry is [ErrCredential],
// naming the host and never the token.
func New(options Options) (*Client, error) {
	credentials := make([]xhttp.Credential, 0, len(options.Credentials))

	for _, host := range slices.Sorted(maps.Keys(options.Credentials)) {
		credential, err := xhttp.NewCredential("Bearer", options.Credentials[host], host)
		if err != nil {
			return nil, fmt.Errorf("%w: for %s: %w", ErrCredential, host, err)
		}

		credentials = append(credentials, credential)
	}

	known := make(map[string]bool, len(options.Credentials))
	for host := range options.Credentials {
		known[host] = true
	}

	return &Client{
		offline: options.Offline, known: known,
		levels: [3]*http.Client{
			Hybrid:    client(options, xhttp.AnyHybrid, credentials),
			Classical: client(options, xhttp.Classical, credentials),
			Legacy:    client(options, xhttp.Legacy, credentials),
		},
	}, nil
}

// client is an HTTP client whose every connection is at one level. The keys a
// server is known by are whatever the public web's authorities issue.
func client(options Options, level xhttp.TLSLevel, credentials []xhttp.Credential) *http.Client {
	made := xhttp.NewClient(xhttp.Config{
		TLS: level, Certificates: xhttp.AnyKeys, Roots: options.Roots, Offline: options.Offline,
	})
	made.Transport = xhttp.Authorize(made.Transport, credentials...)

	return made
}

// HTTP is the client whose every connection is at level, for what reads a host
// itself: it follows the same rules, and presents the same credentials to the
// same hosts.
func (c *Client) HTTP(level Level) *http.Client {
	return c.levels[level]
}

// Get requests what is at address, an https URL, and returns its content, which
// the caller closes. The connection, and any a redirect leads to, is at level.
func (c *Client) Get(ctx context.Context, address string, level Level) (io.ReadCloser, error) {
	if c.offline {
		return nil, fmt.Errorf("%w: %s was needed", ErrOffline, address)
	}

	parsed, err := url.Parse(address)
	if err != nil || parsed.Scheme != https || parsed.Host == "" {
		return nil, fmt.Errorf("%w: %q is not an https URL", ErrTransport, address)
	}

	request, err := http.NewRequestWithContext(ctx, http.MethodGet, address, http.NoBody)
	if err != nil {
		return nil, fmt.Errorf("%w: %q: %w", ErrTransport, address, err)
	}

	if level < Hybrid || level > Legacy {
		return nil, fmt.Errorf("%w: no such level", ErrTransport)
	}

	response, err := c.levels[level].Do(request)
	if err != nil {
		return nil, explain(err, parsed.Host, level)
	}

	switch response.StatusCode {
	case http.StatusOK:
		return response.Body, nil
	case http.StatusNotFound:
		_ = response.Body.Close()

		return nil, fmt.Errorf("%w: %s answered %s (%w)", ErrStatus, address, response.Status, fs.ErrNotExist)
	default:
		_ = response.Body.Close()

		if until, limited := limit(response); limited {
			return nil, fmt.Errorf("%w: %s answered %s: %s%s",
				ErrLimited, address, response.Status, until, presented(c.known, parsed.Host))
		}

		return nil, fmt.Errorf("%w: %s answered %s", ErrStatus, address, response.Status)
	}
}

// limit says whether a response refuses a caller that asked too much, and when
// the host says it answers again. A 403 is a limit only when the host says so:
// GitHub answers 403 with nothing left, and 403 as well for what is forbidden.
func limit(response *http.Response) (until string, limited bool) {
	const none = "0"

	switch {
	case response.StatusCode == http.StatusTooManyRequests:
	case response.StatusCode == http.StatusForbidden && response.Header.Get("Retry-After") != "":
	case response.StatusCode == http.StatusForbidden && response.Header.Get("X-Ratelimit-Remaining") == none:
	default:
		return "", false
	}

	if seconds, err := strconv.ParseInt(response.Header.Get("X-Ratelimit-Reset"), 10, 64); err == nil {
		return "it answers again at " + time.Unix(seconds, 0).UTC().Format(time.RFC3339), true
	}

	if wait, asked := retry.After(response.Header); asked {
		return fmt.Sprintf("it answers again in %d seconds", int64(wait.Round(time.Second)/time.Second)), true
	}

	return "it does not say until when", true
}

// presented says, of a host that limits its callers, whether it was told who
// hermetic is: a host allows more to a caller it knows.
func presented(known map[string]bool, host string) string {
	if known[host] {
		return ""
	}

	return ", and hermetic presented no credential to it"
}

// Read is [Client.Get] for content held in memory: what is at address, whole,
// when it is no longer than limit bytes, and [ErrTooLong] otherwise.
func (c *Client) Read(ctx context.Context, address string, level Level, limit int64) ([]byte, error) {
	body, err := c.Get(ctx, address, level)
	if err != nil {
		return nil, err
	}

	content, err := io.ReadAll(io.LimitReader(body, limit+1))

	if closed := body.Close(); err == nil {
		err = closed
	}

	switch {
	case err != nil:
		return nil, fmt.Errorf("get %s: %w", address, err)
	case int64(len(content)) > limit:
		return nil, fmt.Errorf("%w: %s holds more than %d bytes", ErrTooLong, address, limit)
	default:
		return content, nil
	}
}

// explain is the error of a request that was not answered. A handshake that
// failed is most often a host that offers nothing the level accepts: the error
// says what the manifest can do about it, when it can do something.
func explain(err error, host string, level Level) error {
	switch {
	case errors.Is(err, xhttp.ErrHandshakeRefused) && level == Hybrid:
		return fmt.Errorf("%w: %s refused TLS 1.3 with a post-quantum hybrid key exchange (%w); "+
			"a package settles for less with opt-out.tls-classical (TLS 1.3, the curve P-384 or P-521 alone) "+
			"or opt-out.tls-legacy (whatever the host has)", ErrTransport, host, err)
	case errors.Is(err, xhttp.ErrHandshakeRefused) && level == Classical:
		return fmt.Errorf("%w: %s refused TLS 1.3 with a hybrid key exchange, and with one on the curve "+
			"P-384 or P-521 alone (%w); a package settles for whatever the host has with opt-out.tls-legacy",
			ErrTransport, host, err)
	case errors.Is(err, xhttp.ErrHandshakeRefused), errors.Is(err, xhttp.ErrRedirect),
		errors.Is(err, xhttp.ErrCleartext):
		return fmt.Errorf("%w: %w", ErrTransport, err)
	case errors.Is(err, xhttp.ErrOffline):
		return fmt.Errorf("%w: %w", ErrOffline, err)
	default:
		return fmt.Errorf("get from %s: %w", host, err)
	}
}
