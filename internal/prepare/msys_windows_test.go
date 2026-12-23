//go:build windows

package prepare_test

import (
	"path/filepath"
	"syscall"
	"testing"
)

// attributes is the attributes Windows keeps of a file.
func attributes(t *testing.T, path string) uint32 {
	t.Helper()

	name, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		t.Fatal(err)
	}

	had, err := syscall.GetFileAttributes(name)
	if err != nil {
		t.Fatal(err)
	}

	return had
}

// The runtime of MSYS reads a file as a link only when it has the system
// attribute, which an archive or a cache does not keep: a directory brought
// back without it is given it again when it is prepared.
func TestALinkOfMSYSKeepsItsAttribute(t *testing.T) {
	t.Parallel()

	rigged := newRig(t)

	tools, err := rigged.preparer.Tools(t.Context(), rigged.project, rigged.lock, rigged.linux)
	if err != nil {
		t.Fatal(err)
	}

	link := filepath.Join(tools, "fmt")

	if attributes(t, link)&syscall.FILE_ATTRIBUTE_SYSTEM == 0 {
		t.Fatalf("the link beside fmt has not the system attribute: %#x", attributes(t, link))
	}

	name, err := syscall.UTF16PtrFromString(link)
	if err != nil {
		t.Fatal(err)
	}

	if err = syscall.SetFileAttributes(name, syscall.FILE_ATTRIBUTE_NORMAL); err != nil {
		t.Fatal(err)
	}

	if attributes(t, link)&syscall.FILE_ATTRIBUTE_SYSTEM != 0 {
		t.Fatal("the attribute was not taken from the link")
	}

	if _, err = rigged.preparer.Tools(t.Context(), rigged.project, rigged.lock, rigged.linux); err != nil {
		t.Fatal(err)
	}

	if attributes(t, link)&syscall.FILE_ATTRIBUTE_SYSTEM == 0 {
		t.Errorf("prepared again, the link beside fmt has not the system attribute: %#x", attributes(t, link))
	}

	if got, want := followed(t, tools, "fmt"), recorded(t, tools, "fmt"); got != want {
		t.Errorf("the link beside fmt leads to %q; want %q", got, want)
	}
}
