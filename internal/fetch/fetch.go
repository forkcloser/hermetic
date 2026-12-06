// Package fetch is hermetic's one door to the network: nothing else opens a
// connection.
//
// Every connection is HTTPS over TLS 1.3, and agrees its keys with the
// post-quantum hybrid exchange. A host that offers less is refused, unless the
// request is for a package whose manifest entry gives that protection up by name:
// such a request also offers the classical exchanges, and TLS 1.3 stays required.
// A redirect is followed only to another https URL.
package fetch

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/url"
	"time"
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
	// ErrTooLong is the error for content longer than its reader accepts.
	ErrTooLong = errors.New("content too long")
)

// KeyExchange is what a connection may agree its keys with.
type KeyExchange int

const (
	// HybridOnly offers the post-quantum hybrid exchange and nothing else.
	HybridOnly KeyExchange = iota
	// ClassicalToo offers the classical exchanges as well: for a package that
	// gives the hybrid up by name.
	ClassicalToo
)

const (
	https            = "https"
	handshakeTimeout = 30 * time.Second
	headerTimeout    = time.Minute
	maxRedirects     = 10
)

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
	offline     bool
	credentials map[string]string
	hybrid      *http.Client
	classical   *http.Client
}

// New returns a client.
func New(options Options) *Client {
	return &Client{
		offline:     options.Offline,
		credentials: options.Credentials,
		hybrid:      client(options, []tls.CurveID{tls.X25519MLKEM768}),
		classical:   client(options, nil),
	}
}

// client is an HTTP client under the transport's rules, offering curves, or Go's
// own choice, which starts with the hybrid, when curves is nil.
func client(options Options, curves []tls.CurveID) *http.Client {
	return &http.Client{
		Transport: &http.Transport{
			Proxy: http.ProxyFromEnvironment,
			TLSClientConfig: &tls.Config{
				MinVersion:       tls.VersionTLS13,
				CurvePreferences: curves,
				RootCAs:          options.Roots,
			},
			TLSHandshakeTimeout:   handshakeTimeout,
			ResponseHeaderTimeout: headerTimeout,
			ForceAttemptHTTP2:     true,
		},
		CheckRedirect: func(request *http.Request, via []*http.Request) error {
			switch {
			case len(via) >= maxRedirects:
				return fmt.Errorf("%w: more than %d redirects", ErrTransport, maxRedirects)
			case request.URL.Scheme != https:
				return fmt.Errorf("%w: redirected to %s, which is not https", ErrTransport, request.URL.Redacted())
			default:
				authorize(request, options.Credentials)

				return nil
			}
		},
	}
}

// authorize presents to a request's host the credential that is its own, and
// none otherwise. net/http keeps a credential across a redirect to the same
// name on another port; a host here is a name and a port.
func authorize(request *http.Request, credentials map[string]string) {
	request.Header.Del("Authorization")

	if token := credentials[request.URL.Host]; token != "" {
		request.Header.Set("Authorization", "Bearer "+token)
	}
}

// Get requests what is at address, an https URL, and returns its content, which
// the caller closes. The connection, and any a redirect leads to, agrees its keys
// as exchange says.
func (c *Client) Get(ctx context.Context, address string, exchange KeyExchange) (io.ReadCloser, error) {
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

	authorize(request, c.credentials)

	sender := c.hybrid
	if exchange == ClassicalToo {
		sender = c.classical
	}

	response, err := sender.Do(request)
	if err != nil {
		return nil, explain(err, parsed.Host, exchange)
	}

	switch response.StatusCode {
	case http.StatusOK:
		return response.Body, nil
	case http.StatusNotFound:
		_ = response.Body.Close()

		return nil, fmt.Errorf("%w: %s answered %s (%w)", ErrStatus, address, response.Status, fs.ErrNotExist)
	default:
		_ = response.Body.Close()

		return nil, fmt.Errorf("%w: %s answered %s", ErrStatus, address, response.Status)
	}
}

// Read is [Client.Get] for content held in memory: what is at address, whole,
// when it is no longer than limit bytes, and [ErrTooLong] otherwise.
func (c *Client) Read(ctx context.Context, address string, exchange KeyExchange, limit int64) ([]byte, error) {
	body, err := c.Get(ctx, address, exchange)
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

// explain is the error of a request that was not answered. A handshake the host
// refused, while only the hybrid was offered, is most often a host that does not
// offer it: the error says what the manifest can do about it.
func explain(err error, host string, exchange KeyExchange) error {
	if errors.Is(err, ErrTransport) {
		return err
	}

	// A TLS alert from the host reaches here as a network error with this
	// operation; the alert itself is not exported.
	var refused *net.OpError

	if errors.As(err, &refused) && refused.Op == "remote error" && exchange == HybridOnly {
		return fmt.Errorf("%w: %s refused TLS 1.3 with the post-quantum hybrid key exchange (%w); "+
			"a package gives that protection up with opt-out.tls-pq", ErrTransport, host, err)
	}

	return fmt.Errorf("get from %s: %w", host, err)
}
