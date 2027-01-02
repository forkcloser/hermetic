package approval_test

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/forkcloser/hermetic/internal/approval"
	"github.com/forkcloser/hermetic/internal/manifest"
)

func parse(t *testing.T, version, more string) manifest.Manifest {
	t.Helper()

	parsed, err := manifest.Parse([]byte(`schema = 1
platforms = ["linux/amd64"]
` + more + `

[tools.fmt]
source = "https://example.org/fmt/{version}/fmt-{os}-{arch}"
version = "` + version + `"
unpack = "none"
provides = { fmt = "fmt-{os}-{arch}" }
opt-out.authenticity = "signed by nobody"
`))
	if err != nil {
		t.Fatal(err)
	}

	return parsed
}

func TestARecordCoversTheSameDecisionsAtNoEarlierVersion(t *testing.T) {
	t.Parallel()

	record := approval.Of(parse(t, "1.4.0", ""))

	for name, covered := range map[string]manifest.Manifest{
		"itself":          parse(t, "1.4.0", ""),
		"a later version": parse(t, "1.10.0", ""),
		"another reason":  parse(t, "1.4.0", ""),
	} {
		if err := record.Covers(covered); err != nil {
			t.Errorf("%s: %v; want covered", name, err)
		}
	}

	for name, refused := range map[string]struct {
		manifest manifest.Manifest
		says     string
	}{
		"an earlier version":    {parse(t, "1.3.9", ""), "the earlier 1.3.9"},
		"an unordered version":  {parse(t, "nightly", ""), "cannot be ordered"},
		"a version with a word": {parse(t, "1.4.0p1", ""), "cannot be ordered"},
		"a variable set":        {parse(t, "1.4.0", `env = { MODE = "x" }`), "decides changed"},
		"a variable asked for":  {parse(t, "1.4.0", `pass-env = ["TOKEN"]`), "decides changed"},
		"a directory on PATH":   {parse(t, "1.4.0", `path = ["{project}/bin"]`), "decides changed"},
	} {
		err := record.Covers(refused.manifest)
		if !errors.Is(err, approval.ErrNotAllowed) || !strings.Contains(fmt.Sprint(err), refused.says) {
			t.Errorf("%s: %v; want not allowed, saying %q", name, err, refused.says)
		}
	}
}

// A version with a word against a number is covered by the record of an
// earlier one with that word there, and of no other.
func TestARecordCoversALaterVersionWithItsWord(t *testing.T) {
	t.Parallel()

	record := approval.Of(parse(t, "10.6p1", ""))

	for _, later := range []string{"10.6p1", "10.6p2", "10.7p1"} {
		if err := record.Covers(parse(t, later, "")); err != nil {
			t.Errorf("%s: %v; want covered", later, err)
		}
	}

	for version, says := range map[string]string{
		"10.5p9": "the earlier 10.5p9", "10.7": "cannot be ordered", "10.7rc1": "cannot be ordered",
	} {
		err := record.Covers(parse(t, version, ""))
		if !errors.Is(err, approval.ErrNotAllowed) || !strings.Contains(fmt.Sprint(err), says) {
			t.Errorf("%s: %v; want not allowed, saying %q", version, err, says)
		}
	}
}

func TestARecordIsReadAsItWasWritten(t *testing.T) {
	t.Parallel()

	path := filepath.Join(t.TempDir(), "approval.json")

	if _, present, err := approval.Read(os.ReadFile, path); present || err != nil {
		t.Errorf("no record: present %v, %v", present, err)
	}

	record := approval.Of(parse(t, "1.4.0", ""))

	content, err := record.Encode()
	if err != nil {
		t.Fatal(err)
	}

	if err = os.WriteFile(path, content, 0o600); err != nil {
		t.Fatal(err)
	}

	read, present, err := approval.Read(os.ReadFile, path)
	if err != nil || !present || read.Covers(parse(t, "1.4.0", "")) != nil {
		t.Errorf("the record read back: %+v, present %v, %v", read, present, err)
	}

	if err := os.WriteFile(path, []byte(`{"version": 2}`), 0o600); err != nil {
		t.Fatal(err)
	}

	if _, _, err := approval.Read(os.ReadFile, path); !errors.Is(err, approval.ErrInvalid) {
		t.Errorf("a record of another version: %v; want invalid", err)
	}
}
