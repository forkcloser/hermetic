// Package releasetest plays a publisher for tests: archives, an HTTPS server that
// serves them under hermetic's transport rules, and what GitHub's API says of a
// repository's releases.
package releasetest

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"log/slog"
	"maps"
	"net"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// File is one regular file of an archive.
type File struct {
	Name       string
	Body       string
	Executable bool
	// Link makes the file a symbolic link to it.
	Link string
}

const (
	plainMode      = 0o644
	executableMode = 0o755
)

// TarGz is a gzip-compressed tar archive of files.
func TarGz(t *testing.T, files ...File) []byte {
	t.Helper()

	var archive bytes.Buffer

	compressed := gzip.NewWriter(&archive)
	writer := tar.NewWriter(compressed)

	for _, file := range files {
		mode := int64(plainMode)
		if file.Executable {
			mode = executableMode
		}

		header := &tar.Header{Name: file.Name, Typeflag: tar.TypeReg, Mode: mode, Size: int64(len(file.Body))}
		if file.Link != "" {
			header = &tar.Header{Name: file.Name, Typeflag: tar.TypeSymlink, Mode: mode, Linkname: file.Link}
		}

		if err := writer.WriteHeader(header); err != nil {
			t.Fatal(err)
		}

		if _, err := writer.Write([]byte(file.Body)); err != nil {
			t.Fatal(err)
		}
	}

	if err := errors.Join(writer.Close(), compressed.Close()); err != nil {
		t.Fatal(err)
	}

	return archive.Bytes()
}

// Server is a publisher's HTTPS server.
type Server struct {
	// URL is the server's address, without a trailing slash.
	URL string
	// Roots trusts the server's certificate, and nothing else.
	Roots *x509.CertPool
	// Certificate is the server's certificate, in PEM: what a process of its
	// own is told to trust.
	Certificate []byte

	// silent is set once the server hangs up on whoever connects.
	silent atomic.Bool

	mutex          sync.Mutex
	assets         map[string][]byte
	answers        map[string]http.HandlerFunc
	requests       map[string]int
	authorizations map[string]string
}

// Serve starts a server that answers each path of assets with its content, and
// anything else with 404. It stops when the test ends.
func Serve(t *testing.T, assets map[string][]byte) *Server {
	t.Helper()

	return ServeOffering(t, assets)
}

// ServeOffering is [Serve] for a server that agrees on a key over one of
// exchanges and no other, and over any Go has when none is named.
func ServeOffering(t *testing.T, assets map[string][]byte, exchanges ...tls.CurveID) *Server {
	t.Helper()

	served := &Server{
		assets: map[string][]byte{}, requests: map[string]int{}, authorizations: map[string]string{},
		answers: map[string]http.HandlerFunc{},
		Roots:   x509.NewCertPool(),
	}

	maps.Copy(served.assets, assets)

	server := httptest.NewUnstartedServer(http.HandlerFunc(served.answer))
	server.Config.ErrorLog = slog.NewLogLogger(slog.DiscardHandler, slog.LevelError)
	server.TLS = &tls.Config{CurvePreferences: exchanges, MinVersion: tls.VersionTLS12}
	server.Config.ConnState = func(connection net.Conn, state http.ConnState) {
		if state == http.StateNew && served.silent.Load() {
			_ = connection.Close()
		}
	}
	server.StartTLS()
	t.Cleanup(server.Close)

	served.URL = server.URL
	served.Roots.AddCert(server.Certificate())
	served.Certificate = pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw})

	return served
}

// HangUp makes the server end every connection made to it from now on, before
// a word of it. It keeps its address, which a server that stopped would leave
// to the next one started.
func (s *Server) HangUp() {
	s.silent.Store(true)
}

// Handle makes the server answer a path as handler does, whatever content the
// path has.
func (s *Server) Handle(path string, handler http.HandlerFunc) {
	s.mutex.Lock()
	defer s.mutex.Unlock()

	s.answers[path] = handler
}

// Set changes what the server answers a path with; nil content removes it.
func (s *Server) Set(path string, content []byte) {
	s.mutex.Lock()
	defer s.mutex.Unlock()

	if content == nil {
		delete(s.assets, path)

		return
	}

	s.assets[path] = content
}

// Requests is how many times a path was asked for.
func (s *Server) Requests(path string) int {
	s.mutex.Lock()
	defer s.mutex.Unlock()

	return s.requests[path]
}

// Authorization is the credential a path was last asked for with, or empty.
func (s *Server) Authorization(path string) string {
	s.mutex.Lock()
	defer s.mutex.Unlock()

	return s.authorizations[path]
}

// Release is a release as GitHub's API tells of it.
type Release struct {
	// Tag is the release's tag.
	Tag string
	// Published is when it was published.
	Published time.Time
	// Changed is when a file of it was last replaced, when one was.
	Changed time.Time
	// Prerelease and Draft are GitHub's marks.
	Prerelease, Draft bool
	// Files is the names of its files.
	Files []string
}

func (r Release) answer() map[string]any {
	answer := map[string]any{
		"tag_name": r.Tag, "draft": r.Draft, "prerelease": r.Prerelease,
		"published_at": r.Published.UTC().Format(time.RFC3339),
	}

	files := make([]map[string]any, 0, len(r.Files)+1)

	for _, name := range r.Files {
		files = append(files, map[string]any{"name": name, "updated_at": r.Published.UTC().Format(time.RFC3339)})
	}

	if !r.Changed.IsZero() {
		files = append(files, map[string]any{"updated_at": r.Changed.UTC().Format(time.RFC3339)})
	}

	if len(files) > 0 {
		answer["assets"] = files
	}

	return answer
}

// Publish makes the server answer, as GitHub's API does, for the releases of a
// repository: the list, and each by its tag. The releases are listed in the order
// given.
func (s *Server) Publish(t *testing.T, repository string, releases ...Release) {
	t.Helper()

	listed := make([]map[string]any, 0, len(releases))

	for _, each := range releases {
		listed = append(listed, each.answer())

		one, err := json.Marshal(each.answer())
		if err != nil {
			t.Fatal(err)
		}

		s.Set("/repos/"+repository+"/releases/tags/"+each.Tag, one)
	}

	all, err := json.Marshal(listed)
	if err != nil {
		t.Fatal(err)
	}

	s.Set("/repos/"+repository+"/releases", all)
}

// Describe makes the server answer, as GitHub's API does, for a repository: its
// name and the numbers that identify it and its owner.
func (s *Server) Describe(t *testing.T, repository string, id, owner int64) {
	t.Helper()

	described, err := json.Marshal(map[string]any{
		"id": id, "full_name": repository, "owner": map[string]any{"id": owner},
	})
	if err != nil {
		t.Fatal(err)
	}

	s.Set("/repos/"+repository, described)
}

func (s *Server) answer(writer http.ResponseWriter, request *http.Request) {
	s.mutex.Lock()
	s.requests[request.URL.Path]++
	s.authorizations[request.URL.Path] = request.Header.Get("Authorization")
	content, found := s.assets[request.URL.Path]
	answered := s.answers[request.URL.Path]
	s.mutex.Unlock()

	if answered != nil {
		answered(writer, request)

		return
	}

	if !found {
		http.NotFound(writer, request)

		return
	}

	_, _ = writer.Write(content)
}
