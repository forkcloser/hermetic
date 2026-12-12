package manifest_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/forkcloser/hermetic/internal/manifest"
)

func TestSetVersion(t *testing.T) {
	t.Parallel()

	commented := strings.Replace(described, `version = "1.4.2"`, `version = "1.4.2"   # held for the audit`, 1)

	changed, err := manifest.SetVersion([]byte(commented), "fmt", "1.5.0")
	if err != nil {
		t.Fatal(err)
	}

	// The value's bytes, and no other.
	if want := strings.Replace(commented, `"1.4.2"`, `"1.5.0"`, 1); string(changed) != want {
		t.Errorf("got:\n%s\nwant:\n%s", changed, want)
	}

	if _, err := manifest.SetVersion([]byte(commented), "fmt", "1.5/0"); !errors.Is(err, manifest.ErrInvalid) {
		t.Errorf("a version that is none: got %v", err)
	}

	if _, err := manifest.SetVersion([]byte(commented), "query", "1.5.0"); err == nil {
		t.Error("a tool the manifest does not have: no error")
	}
}
