// Package approval records what a principal allowed a project's manifest to
// decide for the names they type, and says whether a manifest is still within
// it.
//
// A record holds the digest of the manifest's decisions and the version each
// package had. A manifest is covered while its decisions are the same and no
// version went back: a newer version from the same source, vouched for by the
// same identity, is what was allowed.
package approval

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"slices"

	"github.com/forkcloser/hermetic/internal/manifest"
	"github.com/forkcloser/hermetic/internal/version"
)

// Version is the format of a record. One of another is not read as an approval.
const Version = 1

var (
	// ErrNotAllowed is the error for a manifest no record covers.
	ErrNotAllowed = errors.New("not allowed")
	// ErrInvalid is the error for a record that cannot be read.
	ErrInvalid = errors.New("invalid approval")
)

// Record is what was allowed.
type Record struct {
	Version int `json:"version"`
	// Decisions is the digest of the manifest's decisions.
	Decisions string `json:"decisions"`
	// Versions is the version of each package when it was allowed.
	Versions map[string]string `json:"versions"`
}

// Of is the record that allows a manifest as it is.
func Of(from manifest.Manifest) Record {
	return Record{Version: Version, Decisions: from.Decisions().String(), Versions: from.Versions()}
}

// Encode is the record as it is written.
func (r Record) Encode() ([]byte, error) {
	content, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("encode the approval: %w", err)
	}

	return append(content, '\n'), nil
}

// Read reads the record at path, through read, and reports whether there is
// one: whoever decides from several files reads each once, and says how.
func Read(read func(path string) ([]byte, error), path string) (Record, bool, error) {
	content, err := read(path)
	if errors.Is(err, fs.ErrNotExist) {
		return Record{}, false, nil
	}

	if err != nil {
		return Record{}, false, fmt.Errorf("read the approval: %w", err)
	}

	var record Record

	if err := json.Unmarshal(content, &record); err != nil {
		return Record{}, false, fmt.Errorf("%w: %s: %w", ErrInvalid, path, err)
	}

	if record.Version != Version {
		return Record{}, false, fmt.Errorf("%w: %s is of version %d", ErrInvalid, path, record.Version)
	}

	return record, true, nil
}

// Covers reports whether the record allows a manifest, as nil; and as
// [ErrNotAllowed], saying what changed, when it does not.
func (r Record) Covers(current manifest.Manifest) error {
	if r.Decisions != current.Decisions().String() {
		return fmt.Errorf("%w: what the manifest decides changed since it was allowed", ErrNotAllowed)
	}

	now := current.Versions()

	for _, name := range slices.Sorted(maps.Keys(now)) {
		if err := newer(name, r.Versions[name], now[name]); err != nil {
			return err
		}
	}

	return nil
}

// newer is nil when a package's version is the one allowed or a later one. A
// version that cannot be ordered is neither.
func newer(name, allowed, current string) error {
	if allowed == current {
		return nil
	}

	was, ordered := version.Parse(allowed)
	now, alsoOrdered := version.Parse(current)

	if !ordered || !alsoOrdered || !now.Comparable(was) {
		return fmt.Errorf("%w: %s was allowed at %s and is now at %s, which cannot be ordered",
			ErrNotAllowed, name, allowed, current)
	}

	if now.Compare(was) < 0 {
		return fmt.Errorf("%w: %s was allowed at %s and is now at the earlier %s",
			ErrNotAllowed, name, allowed, current)
	}

	return nil
}
