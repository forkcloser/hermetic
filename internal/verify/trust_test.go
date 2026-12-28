package verify_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/forkcloser/hermetic/internal/digest"
	"github.com/forkcloser/hermetic/internal/fetch"
	"github.com/forkcloser/hermetic/internal/verify"
)

// mirror answers the requests for a trust root's repository, in place of the
// network.
type mirror func(request *http.Request) (*http.Response, error)

func (m mirror) RoundTrip(request *http.Request) (*http.Response, error) {
	return m(request)
}

// answering is a repository that answers every file with a status and a body,
// but for the roots after the one built in, of which it has none.
func answering(status int, body string) mirror {
	return func(request *http.Request) (*http.Response, error) {
		answered, content := status, body
		if strings.HasSuffix(request.URL.Path, ".root.json") {
			answered, content = http.StatusNotFound, ""
		}

		return &http.Response{
			StatusCode: answered, Status: strconv.Itoa(answered) + " " + http.StatusText(answered), Request: request,
			Header: http.Header{}, Body: io.NopCloser(strings.NewReader(content)),
		}, nil
	}
}

// refreshed verifies a bundle under the public trust root, as a repository
// behind a mirror publishes it at a time.
func refreshed(t *testing.T, from mirror, at time.Time) error {
	t.Helper()

	refreshing := &verify.Verifier{Trust: verify.Trust{
		Dir: t.TempDir(), Client: &http.Client{Transport: from}, Now: func() time.Time { return at },
	}}

	_, err := refreshing.Bundle(t.Context(), fixture(t, attestation), digest.Of(fixture(t, sbom)), curl())

	return err
}

// A day the root of trust built in has not expired on.
func current() time.Time {
	return time.Date(2026, time.December, 28, 0, 0, 0, 0, time.UTC)
}

func TestATrustRootThatCouldNotBeReadIsARequestThatFailed(t *testing.T) {
	t.Parallel()

	for title, from := range map[string]mirror{
		"no connection": func(*http.Request) (*http.Response, error) {
			return nil, &net.OpError{Op: "dial", Net: "tcp", Err: syscall.ECONNREFUSED}
		},
		"a gateway's answer":           answering(http.StatusBadGateway, "bad gateway"),
		"a file the mirror has not":    answering(http.StatusNotFound, ""),
		"a connection ended in a file": cut,
	} {
		t.Run(title, func(t *testing.T) {
			t.Parallel()

			err := refreshed(t, from, current())

			switch {
			case err == nil:
				t.Fatal("a bundle held under a trust root nobody read")
			case errors.Is(err, verify.ErrTrust):
				t.Errorf("%v: a verdict on a trust root that was not read", err)
			case !fetch.Failed(err) || !errors.Is(err, fetch.ErrUnanswered):
				t.Errorf("%v: not a request that was not answered", err)
			}

			if !strings.Contains(err.Error(), "sigstore's trust root was not read") {
				t.Errorf("%q does not say whose trust root was not read", err)
			}
		})
	}
}

// What ended the request stays what the client said of it: a handshake refused
// is not a server that did not answer, and a caller that gave up is neither.
func TestATrustRootNotReadKeepsWhatEndedTheRequest(t *testing.T) {
	t.Parallel()

	for title, ended := range map[string]error{
		"a handshake refused":   fetch.ErrTransport,
		"a caller that gave up": context.Canceled,
	} {
		t.Run(title, func(t *testing.T) {
			t.Parallel()

			err := refreshed(t, func(*http.Request) (*http.Response, error) {
				return nil, fmt.Errorf("the mirror: %w", ended)
			}, current())

			switch {
			case !errors.Is(err, ended) || !fetch.Failed(err):
				t.Errorf("%v: want the request that failed, as %v", err, ended)
			case errors.Is(err, fetch.ErrUnanswered), errors.Is(err, verify.ErrTrust):
				t.Errorf("%v: said to be a server that did not answer, or a verdict", err)
			}
		})
	}
}

// cut answers every file with a body that ends in an error.
func cut(request *http.Request) (*http.Response, error) {
	if strings.HasSuffix(request.URL.Path, ".root.json") {
		return answering(http.StatusNotFound, "")(request)
	}

	return &http.Response{
		StatusCode: http.StatusOK, Status: http.StatusText(http.StatusOK), Request: request,
		Header: http.Header{}, Body: io.NopCloser(ending{}),
	}, nil
}

// ending is a body whose connection ended.
type ending struct{}

func (ending) Read([]byte) (int, error) {
	return 0, io.ErrUnexpectedEOF
}

func TestATrustRootThatWasReadAndDoesNotHoldIsRefused(t *testing.T) {
	t.Parallel()

	for title, test := range map[string]struct {
		from mirror
		at   time.Time
	}{
		"metadata that is not metadata": {answering(http.StatusOK, "not json"), current()},
		"metadata nobody signed": {
			answering(http.StatusOK, `{"signed":{"_type":"timestamp","spec_version":"1.0","version":1,`+
				`"expires":"2099-01-01T00:00:00Z","meta":{"snapshot.json":{"version":1}}},"signatures":[]}`),
			current(),
		},
		"a root that has expired": {
			answering(http.StatusOK, "not json"), time.Date(2100, time.January, 1, 0, 0, 0, 0, time.UTC),
		},
	} {
		t.Run(title, func(t *testing.T) {
			t.Parallel()

			err := refreshed(t, test.from, test.at)
			if !errors.Is(err, verify.ErrTrust) || fetch.Failed(err) {
				t.Errorf("got %v, want no trust root, and no request that failed", err)
			}
		})
	}
}
