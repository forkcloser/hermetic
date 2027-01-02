package store_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/forkcloser/hermetic/internal/digest"
	"github.com/forkcloser/hermetic/internal/store"
)

// errEndless is what content that never ends answers once it is read far past
// what a store may take of it.
var errEndless = errors.New("read far past the bound")

// endless is content that never ends, and how much of it was read. A store
// that holds no bound would write it until the volume is full: past most it
// fails, and the test with it.
type endless struct{ read, most int64 }

func (e *endless) Read(into []byte) (int, error) {
	if e.read > e.most {
		return 0, errEndless
	}

	e.read += int64(len(into))

	return len(into), nil
}

// A file announced as longer than a tree may hold is not read: a lock states a
// size, and what it states is held to the bound every file of the store is.
func TestAFileAnnouncedAsLongerThanATreeMayHoldIsNotRead(t *testing.T) {
	t.Parallel()

	const most = 1 << 12

	held := openWithin(t, store.Limits{TreeBytes: most})
	longest := strings.Repeat("a", most)

	if _, err := held.PutBlob(t.Context(), strings.NewReader(longest), digest.Of([]byte(longest)), most); err != nil {
		t.Fatalf("the longest file: PutBlob = %v", err)
	}

	longer := longest + "b"
	content := strings.NewReader(longer)

	_, err := held.PutBlob(t.Context(), content, digest.Of([]byte(longer)), most+1)
	if !errors.Is(err, store.ErrTooLarge) || !strings.Contains(err.Error(), "4096 at most") {
		t.Errorf("a byte more: PutBlob = %v; want ErrTooLarge naming 4096 bytes", err)
	}

	if content.Len() != len(longer) {
		t.Errorf("a byte more: %d of its %d bytes were read", len(longer)-content.Len(), len(longer))
	}

	if _, found, err := held.Blob(digest.Of([]byte(longer))); found || err != nil {
		t.Errorf("the refused file is a blob of the store: %v, %v", found, err)
	}

	if left := held.leftovers(t); len(left) != 0 {
		t.Errorf("the refused file left %v behind", left)
	}
}

// A file nobody announced the length of is held to what a tree may hold: one
// served without end is read to that and a byte, and leaves nothing behind.
func TestAFileNobodyAnnouncedIsHeldToWhatATreeMayHold(t *testing.T) {
	t.Parallel()

	const most = 1 << 16

	held := openWithin(t, store.Limits{TreeBytes: most})
	longest := strings.Repeat("a", most)

	name, size, err := held.AddBlob(t.Context(), strings.NewReader(longest))
	if err != nil || size != most || name != digest.Of([]byte(longest)) {
		t.Fatalf("the longest file: AddBlob = %s, %d, %v", name, size, err)
	}

	for title, content := range map[string]*endless{"a byte more": nil, "without end": {most: 4 * most}} {
		var err error

		if content == nil {
			_, _, err = held.AddBlob(t.Context(), strings.NewReader(longest+"a"))
		} else {
			_, _, err = held.AddBlob(t.Context(), content)
		}

		if !errors.Is(err, store.ErrTooLarge) || !strings.Contains(err.Error(), "65536 bytes") {
			t.Errorf("%s: AddBlob = %v; want ErrTooLarge naming 65536 bytes", title, err)
		}

		if content != nil && content.read != most+1 {
			t.Errorf("%s: read %d bytes of it; want %d", title, content.read, most+1)
		}

		if left := held.leftovers(t); len(left) != 0 {
			t.Errorf("%s: the refused file left %v behind", title, left)
		}
	}

	if _, found, err := held.Blob(digest.Of([]byte(longest + "a"))); found || err != nil {
		t.Errorf("the refused file is a blob of the store: %v, %v", found, err)
	}
}
