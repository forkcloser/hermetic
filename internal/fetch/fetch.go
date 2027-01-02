// Package fetch is hermetic's one door to the network: nothing else opens a
// connection.
//
// Every connection is HTTPS, at one of three of xhttp's levels. Unless told
// otherwise it is TLS 1.3 with a post-quantum hybrid key exchange, and a host
// that offers less is refused. A connection to a host the project settles for
// less with, by name, is made at the level it names for that host, and no other
// connection is: [Classical] or [Legacy]. A redirect is followed only to another
// https URL, and the host it leads to is held to that host's own level.
//
// A request that was not answered, or that a server answered with a failure of
// its own that may pass, is sent again a few times before it is a failure of
// the caller's: see again.
package fetch

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"net/http"
	"slices"
	"strconv"
	"time"

	xhttp "go.farcloser.world/xhttp"
	"go.farcloser.world/xhttp/resume"
	"go.farcloser.world/xhttp/retry"
)

var (
	// ErrOffline is the error for any request while offline.
	ErrOffline = errors.New("offline")
	// ErrTransport is the error for a request that could not be made under the
	// transport's rules.
	ErrTransport = errors.New("transport refused")
	// ErrUnanswered is the error for a request no server answered, or answered
	// to the end: no connection could be made, or the one made ended before
	// the answer did.
	ErrUnanswered = errors.New("not answered")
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

// LevelsOf is the level each host is held to, from the protection given up for
// it, as a manifest names one: "tls-classical", "tls-legacy". A host given
// anything else is held to [Hybrid], as one that is not named.
func LevelsOf(givenUp map[string]string) map[string]Level {
	levels := make(map[string]Level, len(givenUp))

	for host, protection := range givenUp {
		for _, level := range []Level{Classical, Legacy} {
			if protection == "tls-"+level.String() {
				levels[host] = level
			}
		}
	}

	return levels
}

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
	// known is the hosts a credential is presented to.
	known map[string]bool
	// levels has one transport for each [Level], in their order.
	levels [3]http.RoundTripper
	// followed is what xhttp's client refuses of a redirect.
	followed func(request *http.Request, via []*http.Request) error
	// http is the client that makes the requests: each connection of its own
	// host's level.
	http *http.Client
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

	made := &Client{
		known: known,
		// A client of xhttp's for that rule alone: it makes no request.
		followed: xhttp.NewClient(xhttp.Config{Offline: true}).CheckRedirect,
	}

	for level, accepted := range map[Level]xhttp.TLSLevel{
		Hybrid: xhttp.AnyHybrid, Classical: xhttp.Classical, Legacy: xhttp.Legacy,
	} {
		// The keys a server is known by are whatever the public web's
		// authorities issue.
		made.levels[level] = resume.NewTransport(retry.NewTransport(xhttp.Authorize(xhttp.NewTransport(xhttp.Config{
			TLS: accepted, Certificates: xhttp.AnyKeys, Roots: options.Roots, Offline: options.Offline,
		}), credentials...), again()), carried())
	}

	return made.For(nil), nil
}

// again is when a request is sent again, and how long after: one that was not
// answered, or was answered by a server that failed for now, seven times at
// most, about half a second after the first and twice as long after each, eight
// seconds at most: some half a minute in all. A registry or a proxy that fails
// does so for longer than a few seconds, and a command that makes hundreds of
// requests meets one.
//
// No attempt begins once forty-five seconds have passed since the first: the
// retry is for a failure that passes within the minute. That is longer than the
// thirty seconds a dial is given, so a connection that could not be made in
// time is tried once more, and shorter than the minute a silent host is given,
// which is not asked again. It ends no attempt, so a request lasts that and one
// attempt at most, and it is no bound on the body. A redirect's target is
// another request, counted from its own first attempt.
//
// A 429 is not among the statuses: a host that says it was asked too much is
// left alone and reported as [ErrLimited], with what it says of when.
func again() retry.Options {
	const (
		retries = 7
		longest = 8 * time.Second
		within  = 45 * time.Second
	)

	return retry.Options{
		Retries: retries, MaxBackoff: longest, Within: within,
		Statuses: []int{
			http.StatusRequestTimeout, http.StatusInternalServerError, http.StatusBadGateway,
			http.StatusServiceUnavailable, http.StatusGatewayTimeout,
		},
	}
}

// carried is how content that stops before its end is carried on: the rest is
// asked for from the byte reached, four times at most for one response, about
// half a second after the first failure and twice as long after each. Each is a
// request as any other, sent again as [again] says.
//
// It is the rest of the same content or nothing: only an answer that names its
// content with a strong validator is carried on, and only by a range that names
// that validator again. A server that has another content by then ends the read
// with the failure it had, and so does one that answers no range. A digest made
// at lock is made from what was read, so this is what keeps another content out
// of it.
func carried() resume.Options {
	const (
		retries = 4
		longest = 8 * time.Second
	)

	return resume.Options{Retries: retries, MaxBackoff: longest}
}

// For is the client that holds each host named to the level named for it, and
// every other host to [Hybrid]. It makes its connections as c does, and shares
// them with it.
func (c *Client) For(levels map[string]Level) *Client {
	scoped := *c

	scoped.http = &http.Client{
		Transport: &byHost{levels: c.levels, of: maps.Clone(levels)}, CheckRedirect: c.followed,
	}

	return &scoped
}

// HTTP is the client's own HTTP client, for what reads a host itself: it
// follows the same rules, holds each host to the same level, and presents the
// same credentials to the same hosts.
func (c *Client) HTTP() *http.Client {
	return c.http
}

// byHost sends each request on the transport of its host's level.
type byHost struct {
	levels [3]http.RoundTripper
	// of is the level of each host held to less than [Hybrid], by the host as
	// a URL writes it, its port included when it has one.
	of map[string]Level
}

func (b *byHost) RoundTrip(request *http.Request) (*http.Response, error) {
	level := b.of[request.URL.Host]

	response, err := b.levels[level].RoundTrip(request)

	switch {
	case err == nil:
	case errors.Is(err, xhttp.ErrHandshakeRefused):
		return nil, &refusal{host: request.URL.Host, level: level, err: err}
	case errors.Is(err, xhttp.ErrHandshakeInterrupted) && level != Legacy:
		return nil, &interruption{host: request.URL.Host, level: level, err: err}
	}

	return response, err //nolint:wrapcheck // the transport's own error: the client names the request.
}

// refusal is a handshake a host refused at the level it is held to. A host
// that offers nothing the level accepts is the most common cause: the error
// says what the manifest can do about it, when it can do something.
type refusal struct {
	host  string
	level Level
	err   error
}

func (r *refusal) Error() string {
	switch r.level {
	case Hybrid:
		return fmt.Sprintf("%s: %s refused TLS 1.3 with a post-quantum hybrid key exchange (%s); %s",
			ErrTransport, r.host, r.err, lesser(r.level, r.host))
	case Classical:
		return fmt.Sprintf("%s: %s refused TLS 1.3 with a hybrid key exchange, and with one on the curve "+
			"P-384 or P-521 alone (%s); %s", ErrTransport, r.host, r.err, lesser(r.level, r.host))
	case Legacy:
	}

	return fmt.Sprintf("%s: %s", ErrTransport, r.err)
}

// lesser is what a manifest writes for a host that a level does not reach:
// nothing at the one that takes whatever a host has.
func lesser(level Level, host string) string {
	const settle = "a project settles for less with a host in its manifest"

	switch level {
	case Hybrid:
		return fmt.Sprintf("%s, under [opt-out.tls-classical] (TLS 1.3, the curve P-384 or P-521 alone) or "+
			"[opt-out.tls-legacy] (whatever the host has): %q = \"<why>\"", settle, host)
	case Classical:
		return fmt.Sprintf("%s, for whatever the host has, under [opt-out.tls-legacy]: %q = \"<why>\"", settle, host)
	case Legacy:
	}

	return ""
}

func (r *refusal) Unwrap() []error {
	return []error{ErrTransport, r.err}
}

// interruption is a handshake the connection ended, with a host held to a
// level that does not take whatever a host has. Nothing says whose doing it
// was, so it stays the failure of the network it may be, [ErrUnanswered], and
// is no [ErrTransport]: but a host that offers nothing the level accepts may
// hang up where another refuses, and the error says what the manifest can do
// then.
type interruption struct {
	host  string
	level Level
	err   error
}

func (i *interruption) Error() string {
	return fmt.Sprintf("the connection to %s ended during the TLS handshake (%s); when it does at every attempt, "+
		"the host may have nothing the level it is held to (%s) accepts: %s",
		i.host, i.err, i.level, lesser(i.level, i.host))
}

func (i *interruption) Unwrap() []error {
	return []error{ErrUnanswered, i.err}
}

// Get requests what is at address, an https URL, and returns its content, which
// the caller closes. Each connection, the first and any a redirect leads to, is
// at its own host's level.
func (c *Client) Get(ctx context.Context, address string) (io.ReadCloser, error) {
	answered, err := c.request(ctx, address)
	if err != nil {
		return nil, err
	}

	return answered, nil
}

// answer is the content of a response, whose read fails as a request does: one
// that stops before its end was not answered.
type answer struct {
	io.ReadCloser

	host string
	// next is where the host says the page after this one is, or nothing.
	next string
}

func (a *answer) Read(into []byte) (int, error) {
	read, err := a.ReadCloser.Read(into)

	switch {
	case err == nil, errors.Is(err, io.EOF), errors.Is(err, context.Canceled):
		return read, err //nolint:wrapcheck // the end, or the caller's own cancellation, as it is.
	default:
		return read, fmt.Errorf("%w in full by %s: %w", ErrUnanswered, a.host, err)
	}
}

// Failed reports whether err is a request that failed, whatever ended it:
// offline, refused by the transport, answered with a status, not answered, or
// given up by its caller. Such an error says nothing of what was asked for.
func Failed(err error) bool {
	for _, cause := range []error{
		ErrOffline, ErrTransport, ErrStatus, ErrUnanswered, context.Canceled, context.DeadlineExceeded,
	} {
		if errors.Is(err, cause) {
			return true
		}
	}

	return false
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
func (c *Client) Read(ctx context.Context, address string, limit int64) ([]byte, error) {
	content, _, err := c.Page(ctx, address, limit)

	return content, err
}

// Page is [Client.Read] for one page of a listing: the page, and the address of
// the page after it as the host gives it, in a Link header whose relation is
// "next" (RFC 8288). A last page has none. The address is the host's word: its
// caller decides whether it is asked.
func (c *Client) Page(ctx context.Context, address string, limit int64) (content []byte, next string, err error) {
	body, err := c.request(ctx, address)
	if err != nil {
		return nil, "", err
	}

	content, err = io.ReadAll(io.LimitReader(body, limit+1))

	if closed := body.Close(); err == nil {
		err = closed
	}

	switch {
	case err != nil:
		return nil, "", fmt.Errorf("get %s: %w", address, err)
	case int64(len(content)) > limit:
		return nil, "", fmt.Errorf("%w: %s holds more than %d bytes", ErrTooLong, address, limit)
	default:
		return content, body.next, nil
	}
}

// request asks for what is at address, and returns the response that has it.
func (c *Client) request(ctx context.Context, address string) (*answer, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, address, http.NoBody)
	if err != nil || request.URL.Host == "" {
		return nil, fmt.Errorf("%w: %q is not the URL of a host", ErrTransport, address)
	}

	host := request.URL.Host

	response, err := c.http.Do(request)
	if err != nil {
		return nil, explain(err, address, host)
	}

	switch response.StatusCode {
	case http.StatusOK:
		return &answer{ReadCloser: response.Body, host: host, next: following(response.Header)}, nil
	case http.StatusNotFound:
		_ = response.Body.Close()

		return nil, fmt.Errorf("%w: %s answered %s (%w)", ErrStatus, address, response.Status, fs.ErrNotExist)
	default:
		_ = response.Body.Close()

		if until, limited := limit(response); limited {
			return nil, fmt.Errorf("%w: %s answered %s: %s%s",
				ErrLimited, address, response.Status, until, presented(c.known, host))
		}

		return nil, fmt.Errorf("%w: %s answered %s", ErrStatus, address, response.Status)
	}
}

// explain is the error of a request that was not answered.
func explain(err error, address, host string) error {
	var (
		refused     *refusal
		interrupted *interruption
	)

	switch {
	case errors.As(err, &refused):
		return refused
	case errors.As(err, &interrupted):
		return interrupted
	case errors.Is(err, xhttp.ErrRedirect), errors.Is(err, xhttp.ErrCleartext):
		return fmt.Errorf("%w: %w", ErrTransport, err)
	case errors.Is(err, xhttp.ErrOffline):
		return fmt.Errorf("%w: %s was needed", ErrOffline, address)
	case errors.Is(err, context.Canceled):
		// The caller gave up: no server failed to answer.
		return fmt.Errorf("get from %s: %w", host, err)
	case untrusted(err):
		return fmt.Errorf("%w: the certificate of %s is not trusted: %w", ErrTransport, host, err)
	default:
		return fmt.Errorf("%w by %s: %w", ErrUnanswered, host, err)
	}
}

// untrusted reports a server whose certificate was not accepted.
func untrusted(err error) bool {
	_, refused := errors.AsType[*tls.CertificateVerificationError](err)

	return refused
}
