package platform_test

import (
	"errors"
	"runtime"
	"strings"
	"testing"

	"github.com/forkcloser/hermetic/internal/platform"
)

func TestParseEveryKnownPlatform(t *testing.T) {
	t.Parallel()

	seen := map[string]bool{}

	for _, known := range platform.All() {
		text := known.String()

		if seen[text] {
			t.Errorf("%s is listed twice", text)
		}

		seen[text] = true

		parsed, err := platform.Parse(text)
		if err != nil {
			t.Errorf("Parse(%q): %v", text, err)
		}

		if parsed != known {
			t.Errorf("Parse(%q) = %v", text, parsed)
		}

		if !strings.HasPrefix(text, parsed.OS()+"/"+parsed.Arch()) {
			t.Errorf("%q does not start with its OS %q and architecture %q", text, parsed.OS(), parsed.Arch())
		}
	}
}

func TestParseRefuses(t *testing.T) {
	t.Parallel()

	for _, text := range []string{
		"",
		"linux",
		"linux/",
		"/amd64",
		"linux/riscv64",
		"plan9/amd64",
		"darwin/amd64",
		"darwin/arm64-musl",
		"windows/amd64-musl",
		"linux/amd64-glibc",
		"Linux/amd64",
		"linux/amd64 ",
		"linux/amd64/extra",
	} {
		if parsed, err := platform.Parse(text); !errors.Is(err, platform.ErrUnknown) {
			t.Errorf("Parse(%q) = %v, %v; want ErrUnknown", text, parsed, err)
		}
	}
}

func TestHost(t *testing.T) {
	t.Parallel()

	host, err := platform.Host()
	if err != nil {
		t.Fatal(err)
	}

	if host.OS() != runtime.GOOS || host.Arch() != runtime.GOARCH {
		t.Errorf("Host() = %s on %s/%s", host, runtime.GOOS, runtime.GOARCH)
	}

	if parsed, err := platform.Parse(host.String()); err != nil || parsed != host {
		t.Errorf("the host %s does not parse back: %v, %v", host, parsed, err)
	}
}
