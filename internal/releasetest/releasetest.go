// Package releasetest plays a publisher for tests: archives, and an HTTPS server
// that serves them under hermetic's transport rules.
package releasetest

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/x509"
	"errors"
	"log/slog"
	"maps"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
)

// File is one regular file of an archive.
type File struct {
	Name       string
	Body       string
	Executable bool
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

	mutex          sync.Mutex
	assets         map[string][]byte
	requests       map[string]int
	authorizations map[string]string
}

// Serve starts a server that answers each path of assets with its content, and
// anything else with 404. It stops when the test ends.
func Serve(t *testing.T, assets map[string][]byte) *Server {
	t.Helper()

	served := &Server{
		assets: maps.Clone(assets), requests: map[string]int{}, authorizations: map[string]string{},
		Roots: x509.NewCertPool(),
	}

	server := httptest.NewUnstartedServer(http.HandlerFunc(served.answer))
	server.Config.ErrorLog = slog.NewLogLogger(slog.DiscardHandler, slog.LevelError)
	server.StartTLS()
	t.Cleanup(server.Close)

	served.URL = server.URL
	served.Roots.AddCert(server.Certificate())

	return served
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

func (s *Server) answer(writer http.ResponseWriter, request *http.Request) {
	s.mutex.Lock()
	s.requests[request.URL.Path]++
	s.authorizations[request.URL.Path] = request.Header.Get("Authorization")
	content, found := s.assets[request.URL.Path]
	s.mutex.Unlock()

	if !found {
		http.NotFound(writer, request)

		return
	}

	_, _ = writer.Write(content)
}
