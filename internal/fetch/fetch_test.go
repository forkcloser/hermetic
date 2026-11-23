package fetch_test

import (
	"crypto/tls"
	"crypto/x509"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/forkcloser/hermetic/internal/fetch"
)

// server is an HTTPS server under test, and what each client offered it.
type server struct {
	*httptest.Server

	mutex   sync.Mutex
	offered [][]tls.CurveID
}

// serve starts a server whose TLS is what configure makes of it.
func serve(t *testing.T, handler http.HandlerFunc, configure func(*tls.Config)) *server {
	t.Helper()

	started := &server{Server: httptest.NewUnstartedServer(handler)}
	// The handshakes these tests have refused are the server's to log.
	started.Config.ErrorLog = slog.NewLogLogger(slog.DiscardHandler, slog.LevelError)
	started.TLS = &tls.Config{
		GetConfigForClient: func(hello *tls.ClientHelloInfo) (*tls.Config, error) {
			started.mutex.Lock()
			defer started.mutex.Unlock()

			started.offered = append(started.offered, hello.SupportedCurves)

			return nil, nil //nolint:nilnil // nil, nil is "use the server's own configuration".
		},
	}

	if configure != nil {
		configure(started.TLS)
	}

	started.StartTLS()
	t.Cleanup(started.Close)

	return started
}

func (s *server) roots() *x509.CertPool {
	roots := x509.NewCertPool()
	roots.AddCert(s.Certificate())

	return roots
}

func (s *server) lastOffer() []tls.CurveID {
	s.mutex.Lock()
	defer s.mutex.Unlock()

	return s.offered[len(s.offered)-1]
}

func content(writer http.ResponseWriter, _ *http.Request) {
	_, _ = io.WriteString(writer, "the content")
}

// get reads what the client gets from address.
func get(t *testing.T, client *fetch.Client, address string, exchange fetch.KeyExchange) (string, error) {
	t.Helper()

	body, err := client.Get(t.Context(), address, exchange)
	if err != nil {
		return "", err
	}

	defer body.Close() //nolint:errcheck // read only: nothing to lose at close.

	read, err := io.ReadAll(body)
	if err != nil {
		t.Fatal(err)
	}

	return string(read), nil
}

func TestGetOffersTheHybridAlone(t *testing.T) {
	t.Parallel()

	served := serve(t, content, nil)
	client := fetch.New(fetch.Options{Roots: served.roots()})

	if read, err := get(t, client, served.URL, fetch.HybridOnly); read != "the content" || err != nil {
		t.Fatalf("Get = %q, %v", read, err)
	}

	if offer := served.lastOffer(); !slices.Equal(offer, []tls.CurveID{tls.X25519MLKEM768}) {
		t.Errorf("the client offered %v, want the hybrid alone", offer)
	}

	if read, err := get(t, client, served.URL, fetch.ClassicalToo); read != "the content" || err != nil {
		t.Fatalf("Get with the classical exchanges too = %q, %v", read, err)
	}

	if offer := served.lastOffer(); len(offer) < 2 || offer[0] != tls.X25519MLKEM768 {
		t.Errorf("with the opt-out the client offered %v, want the hybrid first and others after", offer)
	}
}

func TestGetRefusesAHostWithoutTheHybrid(t *testing.T) {
	t.Parallel()

	served := serve(t, content, func(config *tls.Config) {
		config.CurvePreferences = []tls.CurveID{tls.X25519, tls.CurveP256}
	})
	client := fetch.New(fetch.Options{Roots: served.roots()})

	_, err := get(t, client, served.URL, fetch.HybridOnly)
	if !errors.Is(err, fetch.ErrTransport) {
		t.Fatalf("Get = %v, want ErrTransport", err)
	}

	if !strings.Contains(err.Error(), "opt-out.tls-pq") {
		t.Errorf("the error does not name the opt-out: %v", err)
	}

	if read, err := get(t, client, served.URL, fetch.ClassicalToo); read != "the content" || err != nil {
		t.Errorf("Get with the classical exchanges too = %q, %v", read, err)
	}
}

func TestGetRefusesTLS12Whatever(t *testing.T) {
	t.Parallel()

	served := serve(t, content, func(config *tls.Config) { config.MaxVersion = tls.VersionTLS12 })
	client := fetch.New(fetch.Options{Roots: served.roots()})

	for _, exchange := range []fetch.KeyExchange{fetch.HybridOnly, fetch.ClassicalToo} {
		if read, err := get(t, client, served.URL, exchange); err == nil {
			t.Errorf("Get from a TLS 1.2 host (exchange %v) = %q", exchange, read)
		}
	}
}

func TestGetRefuses(t *testing.T) {
	t.Parallel()

	plain := httptest.NewServer(http.HandlerFunc(content))
	t.Cleanup(plain.Close)

	served := serve(t, func(writer http.ResponseWriter, request *http.Request) {
		switch request.URL.Path {
		case "/to-http":
			http.Redirect(writer, request, plain.URL, http.StatusFound)
		case "/to-https":
			http.Redirect(writer, request, "/content", http.StatusFound)
		case "/content":
			content(writer, request)
		default:
			http.NotFound(writer, request)
		}
	}, nil)

	client := fetch.New(fetch.Options{Roots: served.roots()})

	if read, err := get(t, client, served.URL+"/to-https", fetch.HybridOnly); read != "the content" || err != nil {
		t.Errorf("a redirect to https: Get = %q, %v", read, err)
	}

	for title, test := range map[string]struct {
		client  *fetch.Client
		address string
		want    error
	}{
		"a URL over http":           {client, plain.URL, fetch.ErrTransport},
		"not a URL":                 {client, "://nowhere", fetch.ErrTransport},
		"a file":                    {client, "file:///etc/passwd", fetch.ErrTransport},
		"a redirect to http":        {client, served.URL + "/to-http", fetch.ErrTransport},
		"nothing there":             {client, served.URL + "/missing", fetch.ErrStatus},
		"offline":                   {fetch.New(fetch.Options{Offline: true, Roots: served.roots()}), served.URL + "/content", fetch.ErrOffline},
		"a certificate not trusted": {fetch.New(fetch.Options{}), served.URL + "/content", nil},
	} {
		read, err := get(t, test.client, test.address, fetch.HybridOnly)
		if err == nil || (test.want != nil && !errors.Is(err, test.want)) {
			t.Errorf("%s: Get = %q, %v; want %v", title, read, err, test.want)
		}
	}
}
