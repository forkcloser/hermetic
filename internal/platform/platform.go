// Package platform names what a package is built for: an operating system, an
// architecture and, on Linux, the C library, since a binary linked against glibc
// does not run on musl. Its text form is "linux/amd64", "linux/amd64-musl".
package platform

import (
	"bytes"
	"debug/elf"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"runtime"
	"slices"
	"strings"
)

// ErrUnknown is the error for a platform hermetic does not have a name for.
var ErrUnknown = errors.New("unknown platform")

const (
	darwin  = "darwin"
	linux   = "linux"
	windows = "windows"

	amd64 = "amd64"
	arm64 = "arm64"

	muslSuffix = "-musl"
)

// Platform is one supported platform. The zero value is none; [Parse] and [Host]
// only return platforms of [All].
type Platform struct {
	os   string
	arch string
	musl bool
}

// All is every platform hermetic knows, in the order they are listed in.
func All() []Platform {
	return []Platform{
		{os: darwin, arch: arm64},
		{os: linux, arch: amd64},
		{os: linux, arch: arm64},
		{os: linux, arch: amd64, musl: true},
		{os: linux, arch: arm64, musl: true},
		{os: windows, arch: amd64},
		{os: windows, arch: arm64},
	}
}

// Parse reads a platform in its text form.
func Parse(text string) (Platform, error) {
	for _, known := range All() {
		if known.String() == text {
			return known, nil
		}
	}

	return Platform{}, fmt.Errorf("%w: %q (known: %s)", ErrUnknown, text, list(All()))
}

// Host is the platform of the running system.
func Host() (Platform, error) {
	host := Platform{os: runtime.GOOS, arch: runtime.GOARCH}

	if host.os == linux {
		musl, err := Musl("/")
		if err != nil {
			return Platform{}, err
		}

		host.musl = musl
	}

	if !slices.Contains(All(), host) {
		return Platform{}, fmt.Errorf("%w: this system is %s", ErrUnknown, host)
	}

	return host, nil
}

const (
	// shell is where a Linux system has its shell, a program linked against
	// the system's own C library when it is linked against one.
	shell = "bin/sh"
	// Where each C library installs its dynamic loader.
	muslLoaders  = "lib/ld-musl-*.so.1"
	glibcLoaders = "lib*/ld-linux*.so.*"
	// muslLoader is how the file of musl's loader is named.
	muslLoader = "ld-musl-"
	// longestLoader is the most that is read of the loader a program names: no
	// path is longer.
	longestLoader = 4096
)

// Musl reports whether the C library of the Linux system installed at root is
// musl: the one its shell is linked against, so the one whose dynamic loader
// /bin/sh asks for.
//
// Not the one whose loader is installed: Debian's and Ubuntu's musl package,
// which musl-tools brings in to build for musl, installs musl's loader on a
// system of glibc. A shell that asks for no loader, a static one, or that is
// not read, leaves what is installed to say, and musl's loader with none of
// glibc's is then a system of musl.
func Musl(root string) (bool, error) {
	system := os.DirFS(root)

	if loader := interpreter(system, shell); loader != "" {
		return strings.HasPrefix(path.Base(loader), muslLoader), nil
	}

	musls, err := fs.Glob(system, muslLoaders)
	if err != nil {
		return false, fmt.Errorf("look for the musl loader: %w", err)
	}

	glibcs, err := fs.Glob(system, glibcLoaders)
	if err != nil {
		return false, fmt.Errorf("look for the glibc loader: %w", err)
	}

	return len(musls) > 0 && len(glibcs) == 0, nil
}

// interpreter is the dynamic loader the program at a name of system asks for.
// It is empty for a program that asks for none, and for a file that is no ELF
// program or is not read.
func interpreter(system fs.FS, name string) string {
	file, err := system.Open(name)
	if err != nil {
		return ""
	}

	defer file.Close() //nolint:errcheck // read only: nothing to lose at close.

	anywhere, seeks := file.(io.ReaderAt)
	if !seeks {
		return ""
	}

	program, err := elf.NewFile(anywhere)
	if err != nil {
		return ""
	}

	for _, segment := range program.Progs {
		if segment.Type != elf.PT_INTERP {
			continue
		}

		loader, err := io.ReadAll(io.LimitReader(segment.Open(), longestLoader))
		if err != nil {
			return ""
		}

		// A C string: it ends at its first zero byte.
		loader, _, _ = bytes.Cut(loader, []byte{0})

		return string(loader)
	}

	return ""
}

// OS is the platform's operating system, as Go names it.
func (p Platform) OS() string {
	return p.os
}

// Arch is the platform's architecture, as Go names it.
func (p Platform) Arch() string {
	return p.arch
}

// String is the platform's text form.
func (p Platform) String() string {
	text := p.os + "/" + p.arch
	if p.musl {
		text += muslSuffix
	}

	return text
}

func list(platforms []Platform) string {
	names := make([]string, len(platforms))
	for i, each := range platforms {
		names[i] = each.String()
	}

	return strings.Join(names, ", ")
}
