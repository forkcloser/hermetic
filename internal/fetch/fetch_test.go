package fetch_test

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"maps"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/forkcloser/hermetic/internal/fetch"
	"github.com/forkcloser/hermetic/internal/manifest"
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

// host is the host of a server under test, as a manifest names it.
func host(address string) string { return strings.TrimPrefix(address, "https://") }

// at is the client that holds the host of address to level.
func at(client *fetch.Client, address string, level fetch.Level) *fetch.Client {
	return client.For(map[string]fetch.Level{host(address): level})
}

// get reads what the client gets from address.
func get(t *testing.T, client *fetch.Client, address string) (string, error) {
	t.Helper()

	body, err := client.Get(t.Context(), address)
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

// The exchanges each level offers, beyond those of the level before it.
func hybrids() []tls.CurveID {
	return []tls.CurveID{tls.X25519MLKEM768, tls.SecP256r1MLKEM768, tls.SecP384r1MLKEM1024}
}

func longCurves() []tls.CurveID { return []tls.CurveID{tls.CurveP384, tls.CurveP521} }

func TestGetOffersWhatItsLevelAccepts(t *testing.T) {
	t.Parallel()

	served := serve(t, content, nil)
	client := newFetch(t, fetch.Options{Roots: served.roots()})

	offered := func(level fetch.Level) []tls.CurveID {
		t.Helper()

		if read, err := get(t, at(client, served.URL, level), served.URL); read != "the content" || err != nil {
			t.Fatalf("Get at the level %s = %q, %v", level, read, err)
		}

		return slices.Sorted(slices.Values(served.lastOffer()))
	}

	if offer := offered(fetch.Hybrid); !slices.Equal(offer, slices.Sorted(slices.Values(hybrids()))) {
		t.Errorf("the client offered %v, want the hybrids alone", offer)
	}

	want := slices.Sorted(slices.Values(append(hybrids(), longCurves()...)))
	if offer := offered(fetch.Classical); !slices.Equal(offer, want) {
		t.Errorf("at the classical level the client offered %v, want the hybrids and the long curves alone", offer)
	}

	if offer := offered(fetch.Legacy); !slices.Contains(offer, tls.X25519) || !slices.Contains(offer, tls.CurveP256) {
		t.Errorf("at the legacy level the client offered %v, without the curves of 256 bits", offer)
	}
}

func TestGetRefusesAHostBelowItsLevel(t *testing.T) {
	t.Parallel()

	for name, offering := range map[string]struct {
		configure func(*tls.Config)
		// reached is the strictest level that reaches the host.
		reached fetch.Level
	}{
		"a hybrid":           {func(config *tls.Config) { config.CurvePreferences = hybrids()[:1] }, fetch.Hybrid},
		"a long curve alone": {func(config *tls.Config) { config.CurvePreferences = longCurves()[:1] }, fetch.Classical},
		"curves of 256 bits": {
			func(config *tls.Config) { config.CurvePreferences = []tls.CurveID{tls.X25519, tls.CurveP256} },
			fetch.Legacy,
		},
		"TLS 1.2": {func(config *tls.Config) { config.MaxVersion = tls.VersionTLS12 }, fetch.Legacy},
	} {
		served := serve(t, content, offering.configure)
		client := newFetch(t, fetch.Options{Roots: served.roots()})

		for _, level := range []fetch.Level{fetch.Hybrid, fetch.Classical, fetch.Legacy} {
			read, err := get(t, at(client, served.URL, level), served.URL)

			switch {
			case level >= offering.reached && (read != "the content" || err != nil):
				t.Errorf("a host with %s, at the level %s: %q, %v", name, level, read, err)
			case level < offering.reached && !errors.Is(err, fetch.ErrTransport):
				t.Errorf("a host with %s, at the level %s: %q, %v; want ErrTransport", name, level, read, err)
			case level < offering.reached && !strings.Contains(err.Error(), "[opt-out.tls-legacy]"),
				level < offering.reached && !strings.Contains(err.Error(), `"`+host(served.URL)+`" = "<why>"`):
				t.Errorf("a host with %s, at the level %s: the error does not say what to write: %v", name, level, err)
			}
		}
	}
}

// hangingUp is the address of a host that reads what a client offers and ends
// the connection, with no word of TLS: what some hosts do of an offer they
// have nothing for, and what a network that fails does too.
func hangingUp(t *testing.T) string {
	t.Helper()

	listener, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { _ = listener.Close() })

	go func() {
		for {
			connection, err := listener.Accept()
			if err != nil {
				return
			}

			// The offer is read before the end, so that the end is a close and
			// not a reset.
			_, _ = connection.Read(make([]byte, 16<<10))
			_ = connection.Close()
		}
	}()

	return "https://" + listener.Addr().String()
}

// A handshake the connection ended is nobody's refusal, and stays the failure
// of the network it may be; under a level that asks something of the host, the
// error says what a manifest writes for a host that does it each time.
func TestGetSaysWhatToWriteOfAHostThatHangsUp(t *testing.T) {
	t.Parallel()

	address := hangingUp(t)
	client := newFetch(t, fetch.Options{Roots: x509.NewCertPool()})

	for level, written := range map[fetch.Level]string{
		fetch.Hybrid:    "[opt-out.tls-classical]",
		fetch.Classical: "[opt-out.tls-legacy]",
		fetch.Legacy:    "",
	} {
		// Each at once: a connection that ended is tried again, and waited for.
		t.Run(level.String(), func(t *testing.T) {
			t.Parallel()

			_, err := get(t, at(client, address, level), address)

			switch {
			case !errors.Is(err, fetch.ErrUnanswered) || errors.Is(err, fetch.ErrTransport):
				t.Errorf("at the level %s: %v; want ErrUnanswered, and no ErrTransport", level, err)
			case !strings.Contains(err.Error(), "ended during the TLS handshake") && written != "":
				t.Errorf("at the level %s, the error does not say where the connection ended: %v", level, err)
			case written != "" && (!strings.Contains(err.Error(), written) ||
				!strings.Contains(err.Error(), `"`+host(address)+`" = "<why>"`)):
				t.Errorf("at the level %s, the error does not say what to write: %v", level, err)
			case written == "" && strings.Contains(err.Error(), "opt-out"):
				t.Errorf("at the level %s, the error names something to write, and there is nothing: %v", level, err)
			}
		})
	}
}

func TestLevelsOf(t *testing.T) {
	t.Parallel()

	got := fetch.LevelsOf(map[string]string{
		"long.example":  manifest.OptOutTLSClassical,
		"old.example":   manifest.OptOutTLSLegacy,
		"other.example": manifest.OptOutAuthenticity,
	})

	want := map[string]fetch.Level{"long.example": fetch.Classical, "old.example": fetch.Legacy}
	if !maps.Equal(got, want) {
		t.Errorf("LevelsOf = %v, want %v", got, want)
	}
}

// A level is a host's: what is settled for with one host is not settled for
// with the host it redirects to, nor with any other.
func TestALevelIsItsHostsAlone(t *testing.T) {
	t.Parallel()

	short := func(config *tls.Config) { config.CurvePreferences = []tls.CurveID{tls.X25519, tls.CurveP256} }

	elsewhere := serve(t, content, short)
	settled := serve(t, func(writer http.ResponseWriter, request *http.Request) {
		if request.URL.Path == "/elsewhere" {
			http.Redirect(writer, request, elsewhere.URL+"/", http.StatusFound)

			return
		}

		content(writer, request)
	}, short)

	roots := settled.roots()
	roots.AddCert(elsewhere.Certificate())

	client := at(newFetch(t, fetch.Options{Roots: roots}), settled.URL, fetch.Legacy)

	if read, err := get(t, client, settled.URL+"/"); read != "the content" || err != nil {
		t.Fatalf("the host settled for: %q, %v", read, err)
	}

	for title, address := range map[string]string{
		"another host":               elsewhere.URL + "/",
		"a redirect to another host": settled.URL + "/elsewhere",
	} {
		_, err := get(t, client, address)
		if !errors.Is(err, fetch.ErrTransport) || !strings.Contains(err.Error(), host(elsewhere.URL)+" refused") {
			t.Errorf("%s: Get = %v; want ErrTransport, naming the host that refused", title, err)
		}
	}

	// What reads a host itself is held to the same.
	request, err := http.NewRequestWithContext(t.Context(), http.MethodGet, elsewhere.URL+"/", http.NoBody)
	if err != nil {
		t.Fatal(err)
	}

	if response, err := client.HTTP().Do(request); err == nil {
		_ = response.Body.Close()

		t.Error("the HTTP client reached a host below its level")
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
		case "/spent":
			writer.Header().Set("X-Ratelimit-Remaining", "0")
			writer.Header().Set("X-Ratelimit-Reset", "1797120000")
			writer.WriteHeader(http.StatusForbidden)
		case "/slow-down":
			writer.Header().Set("Retry-After", "30")
			writer.WriteHeader(http.StatusTooManyRequests)
		case "/come-back":
			writer.Header().Set("Retry-After", time.Now().Add(time.Hour).UTC().Format(http.TimeFormat))
			writer.WriteHeader(http.StatusTooManyRequests)
		case "/forbidden":
			writer.Header().Set("X-Ratelimit-Remaining", "12")
			writer.WriteHeader(http.StatusForbidden)
		default:
			http.NotFound(writer, request)
		}
	}, nil)

	client := newFetch(t, fetch.Options{Roots: served.roots()})

	for path, limited := range map[string]bool{
		"/spent": true, "/slow-down": true, "/come-back": true, "/forbidden": false,
	} {
		_, err := get(t, client, served.URL+path)
		if !errors.Is(err, fetch.ErrStatus) || errors.Is(err, fetch.ErrLimited) != limited {
			t.Errorf("%s: Get = %v; a limit reached: want %t", path, err, limited)
		}
	}

	_, spent := get(t, client, served.URL+"/spent")
	if spent == nil || !strings.Contains(spent.Error(), "2026-12-13T00:00:00Z") ||
		!strings.Contains(spent.Error(), "no credential") {
		t.Errorf("a limit reached: Get = %v; want when the host answers again, and that it was told nothing", spent)
	}

	// A wait is said whichever way the host writes it: in seconds, or as the
	// date it ends at.
	if _, slow := get(t, client, served.URL+"/slow-down"); slow == nil ||
		!strings.Contains(slow.Error(), "it answers again in 30 seconds") {
		t.Errorf("a wait in seconds: Get = %v", slow)
	}

	if _, later := get(t, client, served.URL+"/come-back"); later == nil ||
		!strings.Contains(later.Error(), "it answers again in 3") || !strings.Contains(later.Error(), " seconds") {
		t.Errorf("a wait until a date an hour away: Get = %v; want it in seconds, some 3600 of them", later)
	}

	if read, err := get(t, client, served.URL+"/to-https"); read != "the content" || err != nil {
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
		"offline":                   {newFetch(t, fetch.Options{Offline: true, Roots: served.roots()}), served.URL + "/content", fetch.ErrOffline},
		"a certificate not trusted": {newFetch(t, fetch.Options{}), served.URL + "/content", fetch.ErrTransport},
		"nothing listening":         {client, nowhere, fetch.ErrUnanswered},
	} {
		read, err := get(t, test.client, test.address)
		if !errors.Is(err, test.want) || !fetch.Failed(err) {
			t.Errorf("%s: Get = %q, %v; want %v, and a request that failed", title, read, err, test.want)
		}
	}
}

// nowhere is an address of this machine no connection can be made to: port 0
// is the one a listener is never given, so that no server of another test is
// there by the time it is dialled.
const nowhere = "https://127.0.0.1:0/content"

// Content that stops before its end was not answered, and a request its caller
// gave up is the caller's: both are requests that failed, and say nothing of
// the content.
func TestContentThatStopsAndARequestGivenUpAreRequestsThatFailed(t *testing.T) {
	t.Parallel()

	ctx, giveUp := context.WithCancel(t.Context())
	defer giveUp()

	served := serve(t, func(writer http.ResponseWriter, request *http.Request) {
		if request.URL.Path == "/waits" {
			giveUp()
			<-request.Context().Done()

			return
		}

		// More is announced than is sent.
		writer.Header().Set("Content-Length", "4096")
		_, _ = io.WriteString(writer, "the beginning")
	}, nil)

	client := newFetch(t, fetch.Options{Roots: served.roots()})

	if read, err := client.Read(t.Context(), served.URL+"/stops", 1<<20); !errors.Is(err, fetch.ErrUnanswered) ||
		!fetch.Failed(err) || !strings.Contains(err.Error(), "not answered in full by "+host(served.URL)) {
		t.Errorf("content that stops: Read = %q, %v; want ErrUnanswered, naming the host", read, err)
	}

	if _, err := client.Get(ctx, served.URL+"/waits"); !errors.Is(err, context.Canceled) ||
		errors.Is(err, fetch.ErrUnanswered) || !fetch.Failed(err) {
		t.Errorf("a request given up: Get = %v; want the caller's cancellation, and no ErrUnanswered", err)
	}

	if fetch.Failed(nil) || fetch.Failed(fetch.ErrTooLong) || fetch.Failed(io.ErrUnexpectedEOF) {
		t.Error("Failed says of what is no request's failure that it is one")
	}
}

// Content that stops before its end is asked for again from the byte it
// reached, when the answer named it with a strong validator: the rest of the
// same content, a bounded number of times, and never a piece of another, which
// a range that does not name that validator again may be.
func TestContentThatStopsIsCarriedOnFromWhereItStopped(t *testing.T) {
	t.Parallel()

	const (
		first  = "the beginning, "
		rest   = "and the end"
		named  = `"one"`
		length = len(first) + len(rest)
	)

	var mutex sync.Mutex

	// asked is what each request for a path said of the part it wants.
	asked := map[string][]string{}

	served := serve(t, func(writer http.ResponseWriter, request *http.Request) {
		header := request.Header
		said := header.Get("Range") + " if " + header.Get("If-Range") + " as " + header.Get("Authorization")

		mutex.Lock()

		asked[request.URL.Path] = append(asked[request.URL.Path], said)
		mutex.Unlock()

		ranged := request.Header.Get("Range") != ""

		switch {
		case request.URL.Path == "/unnamed":
		case request.URL.Path == "/weak":
			writer.Header().Set("ETag", "W/"+named)
		case request.URL.Path == "/republished" && ranged:
			// Another content is there now: all of it, as If-Range asks.
			writer.Header().Set("ETag", `"two"`)
			_, _ = io.WriteString(writer, "another content altogether")

			return
		case request.URL.Path == "/stops" && ranged:
			// The rest is never there: the range is answered with nothing.
			writer.Header().Set("ETag", named)
			writer.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", len(first), length-1, length))
			writer.Header().Set("Content-Length", strconv.Itoa(len(rest)))
			writer.WriteHeader(http.StatusPartialContent)

			return
		case request.URL.Path == "/silent" && ranged:
			// A range of another content, and nothing that says of which.
			writer.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", len(first), length-1, length))
			writer.WriteHeader(http.StatusPartialContent)
			_, _ = io.WriteString(writer, "ALTOGETHER.")

			return
		case ranged:
			writer.Header().Set("ETag", named)
			writer.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", len(first), length-1, length))
			writer.WriteHeader(http.StatusPartialContent)
			_, _ = io.WriteString(writer, rest)

			return
		default:
			writer.Header().Set("ETag", named)
		}

		// More is announced than is sent.
		writer.Header().Set("Content-Length", strconv.Itoa(length))
		_, _ = io.WriteString(writer, first)
	}, nil)

	// The host's credential goes with the request for the rest as with the
	// first.
	client := newFetch(t, fetch.Options{
		Roots: served.roots(), Credentials: map[string]string{host(served.URL): "a-secret"},
	})

	const (
		once = " if  as Bearer a-secret"
		then = " as Bearer a-secret"
	)

	whole := "bytes=" + strconv.Itoa(len(first)) + "- if " + named + then

	for path, want := range map[string]struct {
		content string
		asked   []string
	}{
		"/carried": {first + rest, []string{once, whole}},
		// Nothing says the rest is of the same content.
		"/unnamed":     {"", []string{once}},
		"/weak":        {"", []string{once}},
		"/republished": {"", []string{once, whole}},
		"/silent":      {"", []string{once, whole}},
		"/stops":       {"", []string{once, whole, whole, whole, whole}},
	} {
		t.Run(path, func(t *testing.T) {
			t.Parallel()

			read, err := client.Read(t.Context(), served.URL+path, 1<<20)

			mutex.Lock()
			requests := slices.Clone(asked[path])
			mutex.Unlock()

			switch {
			case string(read) != want.content || !slices.Equal(requests, want.asked):
				t.Errorf("Read = %q, %v, after the requests %q; want %q after %q",
					read, err, requests, want.content, want.asked)
			case want.content == "" && (!errors.Is(err, fetch.ErrUnanswered) || !fetch.Failed(err)):
				t.Errorf("Read = %v; want ErrUnanswered", err)
			case want.content != "" && err != nil:
				t.Errorf("Read = %v; want the content whole", err)
			}
		})
	}
}

// A request a server failed for now is sent again, a bounded number of times,
// and one a server answered is not: what it does not have, a limit it says is
// reached, a wait it asks for that is longer than hermetic waits.
func TestGetSendsAgainWhatAServerFailedForNow(t *testing.T) {
	t.Parallel()

	// How long a host that fails slowly takes to.
	const slow = 4500 * time.Millisecond

	var mutex sync.Mutex

	asked := map[string]int{}

	// failing answers the status a path names, with the wait it asks for when
	// it asks for one: "/503", "/503/8".
	failing := func(writer http.ResponseWriter, path string) {
		named, wait, _ := strings.Cut(strings.TrimPrefix(path, "/"), "/")

		status, err := strconv.Atoi(named)
		if err != nil {
			status = http.StatusNotFound
		}

		if wait != "" {
			writer.Header().Set("Retry-After", wait)
		}

		writer.WriteHeader(status)
	}

	served := serve(t, func(writer http.ResponseWriter, request *http.Request) {
		mutex.Lock()
		asked[request.URL.Path]++
		times := asked[request.URL.Path]
		mutex.Unlock()

		path, passes := strings.CutPrefix(request.URL.Path, "/then-passes")

		path, slowly := strings.CutPrefix(path, "/slowly")
		if slowly {
			select {
			case <-time.After(slow):
			case <-request.Context().Done():
			}
		}

		switch {
		case passes && times > 2, request.URL.Path == "/503/8" && times > 1:
			content(writer, request)
		default:
			failing(writer, path)
		}
	}, nil)

	client := newFetch(t, fetch.Options{Roots: served.roots()})

	times := func(path string) int {
		mutex.Lock()
		defer mutex.Unlock()

		return asked[path]
	}

	for path, want := range map[string]struct {
		read   string
		err    error
		asked  int
		waited time.Duration
	}{
		// Each status sent again for, failed twice and then answered.
		"/then-passes/408": {read: "the content", asked: 3},
		"/then-passes/500": {read: "the content", asked: 3},
		"/then-passes/502": {read: "the content", asked: 3},
		"/then-passes/503": {read: "the content", asked: 3},
		"/then-passes/504": {read: "the content", asked: 3},
		// A host that fails at every attempt is asked eight times, over some
		// half a minute.
		"/503": {err: fetch.ErrStatus, asked: 8, waited: 20 * time.Second},
		// Eight seconds is the longest wait a server is given, and it is given.
		"/503/8": {read: "the content", asked: 2, waited: 8 * time.Second},
		"/503/9": {err: fetch.ErrStatus, asked: 1},
		// No attempt begins once forty-five seconds have passed since the
		// first. This host takes four and a half to fail and asks for eight
		// each time: the fourth attempt begins at 37.5, and a fifth would at 50.
		"/slowly/503/8": {err: fetch.ErrStatus, asked: 4, waited: 42 * time.Second},
		"/429":          {err: fetch.ErrLimited, asked: 1},
		"/501":          {err: fetch.ErrStatus, asked: 1},
		"/missing":      {err: fs.ErrNotExist, asked: 1},
	} {
		t.Run(path, func(t *testing.T) {
			t.Parallel()

			began := time.Now()

			read, err := get(t, client, served.URL+path)
			if read != want.read || !errors.Is(err, want.err) {
				t.Errorf("Get = %q, %v; want %q, %v", read, err, want.read, want.err)
			}

			if sent := times(path); sent != want.asked {
				t.Errorf("the server was asked %d times, want %d", sent, want.asked)
			}

			if waited := time.Since(began); waited < want.waited {
				t.Errorf("answered after %s; want the %s the server asked for", waited, want.waited)
			}
		})
	}

	// What reads a host itself is carried the same way.
	t.Run("the HTTP client", func(t *testing.T) {
		t.Parallel()

		const path = "/then-passes/502/for-a-reader-of-the-host"

		request, err := http.NewRequestWithContext(t.Context(), http.MethodGet, served.URL+path, http.NoBody)
		if err != nil {
			t.Fatal(err)
		}

		response, err := client.HTTP().Do(request)
		if err != nil {
			t.Fatal(err)
		}

		_ = response.Body.Close()

		if response.StatusCode != http.StatusOK || times(path) != 3 {
			t.Errorf("answered %s after %d requests; want 200 after 3", response.Status, times(path))
		}
	})
}

func TestACredentialGoesToItsHostAlone(t *testing.T) {
	t.Parallel()

	var mutex sync.Mutex

	presented := map[string]string{}

	record := func(name string) http.HandlerFunc {
		return func(writer http.ResponseWriter, request *http.Request) {
			mutex.Lock()
			presented[name] = request.Header.Get("Authorization")
			mutex.Unlock()

			content(writer, request)
		}
	}

	other := serve(t, record("other"), nil)

	forge := serve(t, func(writer http.ResponseWriter, request *http.Request) {
		if request.URL.Path == "/elsewhere" {
			http.Redirect(writer, request, other.URL+"/", http.StatusFound)

			return
		}

		record("forge")(writer, request)
	}, nil)

	roots := forge.roots()
	roots.AddCert(other.Certificate())

	client := newFetch(t, fetch.Options{
		Roots:       roots,
		Credentials: map[string]string{strings.TrimPrefix(forge.URL, "https://"): "a-secret"},
	})

	for _, address := range []string{forge.URL + "/", other.URL + "/"} {
		if _, err := get(t, client, address); err != nil {
			t.Fatal(err)
		}
	}

	if presented["forge"] != "Bearer a-secret" || presented["other"] != "" {
		t.Errorf("presented: %q", presented)
	}

	// Where the forge sends the client is not the forge.
	if _, err := get(t, client, forge.URL+"/elsewhere"); err != nil {
		t.Fatal(err)
	}

	if presented["other"] != "" {
		t.Errorf("a redirect carried the credential to another host: %q", presented["other"])
	}
}

// net/http names the address that redirected in Referer, and a host that reads
// it may answer with a page for a browser in place of the file.
func TestARedirectSaysNothingOfWhereItCameFrom(t *testing.T) {
	t.Parallel()

	var mutex sync.Mutex

	said := map[string][]string{}

	record := func(name string) http.HandlerFunc {
		return func(writer http.ResponseWriter, request *http.Request) {
			mutex.Lock()
			defer mutex.Unlock()

			said[name] = append(said[name], request.Header.Values("Referer")...)
			said[name+" asked"] = append(said[name+" asked"], request.URL.Path)

			content(writer, request)
		}
	}

	other := serve(t, record("other"), nil)

	first := serve(t, func(writer http.ResponseWriter, request *http.Request) {
		switch request.URL.Path {
		case "/elsewhere":
			http.Redirect(writer, request, other.URL+"/file", http.StatusFound)
		case "/moved":
			http.Redirect(writer, request, "/twice", http.StatusMovedPermanently)
		case "/twice":
			http.Redirect(writer, request, "/file", http.StatusFound)
		default:
			record("first")(writer, request)
		}
	}, nil)

	roots := first.roots()
	roots.AddCert(other.Certificate())

	client := newFetch(t, fetch.Options{Roots: roots})

	for _, path := range []string{"/elsewhere", "/moved"} {
		if read, err := get(t, client, first.URL+path); err != nil || read != "the content" {
			t.Fatalf("%s: read %q, %v", path, read, err)
		}
	}

	mutex.Lock()
	defer mutex.Unlock()

	for _, name := range []string{"other", "first"} {
		if asked := said[name+" asked"]; !slices.Equal(asked, []string{"/file"}) {
			t.Errorf("%s was asked for %q; want /file once", name, asked)
		}

		if len(said[name]) != 0 {
			t.Errorf("%s was told where the request came from: %q", name, said[name])
		}
	}
}

func TestReadHoldsContentToALength(t *testing.T) {
	t.Parallel()

	served := serve(t, func(writer http.ResponseWriter, request *http.Request) {
		if request.URL.Path == "/absent" {
			http.NotFound(writer, request)

			return
		}

		content(writer, request)
	}, nil)
	client := newFetch(t, fetch.Options{Roots: served.roots()})

	read, err := client.Read(t.Context(), served.URL+"/", int64(len("the content")))
	if err != nil || string(read) != "the content" {
		t.Fatalf("got %q, %v", read, err)
	}

	if _, err = client.Read(t.Context(), served.URL+"/", 3); !errors.Is(err, fetch.ErrTooLong) {
		t.Errorf("got %v, want content too long", err)
	}

	_, err = client.Read(t.Context(), served.URL+"/absent", 100)
	if !errors.Is(err, fs.ErrNotExist) || !errors.Is(err, fetch.ErrStatus) {
		t.Errorf("got %v, want a status that says the server does not have it", err)
	}
}

// newFetch is a client, or the end of the test.
func newFetch(t *testing.T, options fetch.Options) *fetch.Client {
	t.Helper()

	client, err := fetch.New(options)
	if err != nil {
		t.Fatal(err)
	}

	return client
}
