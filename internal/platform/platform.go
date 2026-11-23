// Package platform names what a package is built for: an operating system, an
// architecture and, on Linux, the C library, since a binary linked against glibc
// does not run on musl. Its text form is "linux/amd64", "linux/amd64-musl".
package platform

import (
	"errors"
	"fmt"
	"path/filepath"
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
		// musl's dynamic loader is installed under this name on every musl system,
		// and on no other.
		loaders, err := filepath.Glob("/lib/ld-musl-*.so.1")
		if err != nil {
			return Platform{}, fmt.Errorf("look for the musl loader: %w", err)
		}

		host.musl = len(loaders) > 0
	}

	if !slices.Contains(All(), host) {
		return Platform{}, fmt.Errorf("%w: this system is %s", ErrUnknown, host)
	}

	return host, nil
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
