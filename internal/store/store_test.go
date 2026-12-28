package store_test

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/forkcloser/go-compress/xz"
	"github.com/forkcloser/go-compress/zstd"

	"github.com/forkcloser/hermetic/internal/digest"
	"github.com/forkcloser/hermetic/internal/store"
	"github.com/forkcloser/hermetic/internal/store/storetest"
)

// rig is a store in a temporary directory.
type rig struct {
	*store.Store

	dir, verified string
}

func open(t *testing.T) rig {
	t.Helper()

	base := t.TempDir()
	storetest.Writable(t, base)

	return reopen(t, filepath.Join(base, "store"), filepath.Join(base, "verified"))
}

// openWithin opens a store that unpacks within limits.
func openWithin(t *testing.T, limits store.Limits) rig {
	t.Helper()

	base := t.TempDir()
	storetest.Writable(t, base)

	opened, err := store.Open(store.Places{
		Trees: filepath.Join(
			base,
			"store",
		),
		Blobs:    filepath.Join(base, "store"),
		Verified: filepath.Join(base, "verified"),
	}, limits)
	if err != nil {
		t.Fatal(err)
	}

	return rig{Store: opened, dir: filepath.Join(base, "store"), verified: filepath.Join(base, "verified")}
}

// reopen opens the store in dir with the records in verified: a fresh verified is
// what a store restored from a cache looks like.
func reopen(t *testing.T, dir, verified string) rig {
	t.Helper()

	opened, err := store.Open(store.Places{Trees: dir, Blobs: dir, Verified: verified}, store.Limits{})
	if err != nil {
		t.Fatal(err)
	}

	return rig{Store: opened, dir: dir, verified: verified}
}

// restored is the same store as a root that verified none of it would see it.
func (r rig) restored(t *testing.T) rig {
	t.Helper()

	return reopen(t, r.dir, filepath.Join(t.TempDir(), "verified"))
}

// leftovers lists what an operation left in the store's temporary directory.
func (r rig) leftovers(t *testing.T) []string {
	t.Helper()

	items, err := os.ReadDir(filepath.Join(r.dir, "tmp"))
	if err != nil {
		t.Fatal(err)
	}

	names := make([]string, len(items))
	for i, item := range items {
		names[i] = item.Name()
	}

	return names
}

func (r rig) put(t *testing.T, content string) digest.Digest {
	t.Helper()

	name := digest.Of([]byte(content))

	if _, err := r.PutBlob(t.Context(), strings.NewReader(content), name, int64(len(content))); err != nil {
		t.Fatal(err)
	}

	return name
}

// item is one entry of a tar archive under test.
type item struct {
	name string
	// kind is a tar type flag; the zero value is a regular file.
	kind   byte
	mode   int64
	body   string
	target string
	// modified varies what a tree's digest must not depend on.
	modified time.Time
}

func targz(t *testing.T, items ...item) string {
	t.Helper()

	return tarred(t, func(into io.Writer) (io.WriteCloser, error) { return gzip.NewWriter(into), nil }, items...)
}

// tarred is the items as a tar archive, compressed by compressor.
func tarred(t *testing.T, compressor func(io.Writer) (io.WriteCloser, error), items ...item) string {
	t.Helper()

	var archive bytes.Buffer

	compressed, err := compressor(&archive)
	if err != nil {
		t.Fatal(err)
	}

	writer := tar.NewWriter(compressed)

	for _, each := range items {
		header := &tar.Header{
			Name: each.name, Typeflag: each.kind, Mode: each.mode, Linkname: each.target,
			Size: int64(len(each.body)), ModTime: each.modified,
		}

		if header.Typeflag == 0 {
			header.Typeflag = tar.TypeReg
		}

		if header.Mode == 0 {
			header.Mode = 0o644
		}

		if err := writer.WriteHeader(header); err != nil {
			t.Fatal(err)
		}

		if _, err := writer.Write([]byte(each.body)); err != nil {
			t.Fatal(err)
		}
	}

	if err := errors.Join(writer.Close(), compressed.Close()); err != nil {
		t.Fatal(err)
	}

	return archive.String()
}

// zipped is the items as a zip archive, as a Unix zip writes one.
func zipped(t *testing.T, items ...item) string {
	t.Helper()

	var archive bytes.Buffer

	writer := zip.NewWriter(&archive)

	for _, each := range items {
		header := &zip.FileHeader{Name: each.name, Method: zip.Deflate}
		body := each.body

		mode := fs.FileMode(each.mode)
		if mode == 0 {
			mode = 0o644
		}

		switch each.kind {
		case tar.TypeDir:
			mode |= fs.ModeDir
		case tar.TypeSymlink:
			mode |= fs.ModeSymlink
			body = each.target
		case tar.TypeFifo:
			mode |= fs.ModeNamedPipe
		}

		header.SetMode(mode)

		entry, err := writer.CreateHeader(header)
		if err != nil {
			t.Fatal(err)
		}

		if _, err := entry.Write([]byte(body)); err != nil {
			t.Fatal(err)
		}
	}

	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}

	return archive.String()
}

// tool is an archive as a release ships one: a directory, an executable, a
// document, and a link to the executable.
func tool() []item {
	return []item{
		{name: "tool/", kind: tar.TypeDir, mode: 0o755},
		{name: "tool/bin/tool", mode: 0o755, body: "#!/bin/sh\necho tool\n"},
		{name: "tool/README", body: "read me\n"},
		{name: "tool/libexec/tool", kind: tar.TypeSymlink, target: "../bin/tool"},
	}
}

func TestPutBlob(t *testing.T) {
	t.Parallel()

	held := open(t)
	content := "the bytes of a release asset"
	name := digest.Of([]byte(content))

	if _, found, err := held.Blob(name); found || err != nil {
		t.Fatalf("before PutBlob: held %v, %v", found, err)
	}

	path, err := held.PutBlob(t.Context(), strings.NewReader(content), name, int64(len(content)))
	if err != nil {
		t.Fatal(err)
	}

	if read, readErr := os.ReadFile(path); readErr != nil || string(read) != content {
		t.Errorf("the blob holds %q, %v", read, readErr)
	}

	if mode := modeOf(t, path); mode != onDisk(0o400) {
		t.Errorf("the blob has mode %v, want a read-only file", mode)
	}

	if found, isHeld, heldErr := held.Blob(name); found != path || !isHeld || heldErr != nil {
		t.Errorf("Blob = %q, %v, %v; want %q", found, isHeld, heldErr, path)
	}

	again, err := held.PutBlob(t.Context(), strings.NewReader("never read"), name, 0)
	if again != path || err != nil {
		t.Errorf("a second PutBlob = %q, %v; want the blob already held", again, err)
	}

	if left := held.leftovers(t); len(left) != 0 {
		t.Errorf("PutBlob left %v behind", left)
	}
}

func TestPutBlobRefusesWhatWasNotAnnounced(t *testing.T) {
	t.Parallel()

	content := "the bytes of a release asset"
	name := digest.Of([]byte(content))

	for title, test := range map[string]struct {
		content string
		size    int64
	}{
		"other content of the same size": {strings.Repeat("x", len(content)), int64(len(content))},
		"longer than announced":          {content + "and more", int64(len(content))},
		"shorter than announced":         {content[:5], int64(len(content))},
		"announced shorter":              {content, int64(len(content) - 1)},
		"announced longer":               {content, int64(len(content) + 1)},
	} {
		t.Run(title, func(t *testing.T) {
			t.Parallel()

			held := open(t)

			if _, err := held.PutBlob(t.Context(),
				strings.NewReader(test.content),
				name,
				test.size,
			); !errors.Is(
				err,
				store.ErrMismatch,
			) {
				t.Fatalf("PutBlob = %v, want ErrMismatch", err)
			}

			if _, found, err := held.Blob(name); found || err != nil {
				t.Errorf("the store holds the refused blob: %v, %v", found, err)
			}

			if left := held.leftovers(t); len(left) != 0 {
				t.Errorf("the refused blob left %v behind", left)
			}
		})
	}
}

func TestPutBlobFromSeveralWritersAtOnce(t *testing.T) {
	t.Parallel()

	held := open(t)
	content := strings.Repeat("the same asset, fetched by many. ", 4096)
	name := digest.Of([]byte(content))

	var writers sync.WaitGroup

	failures := make(chan error, 8)

	for range cap(failures) {
		writers.Go(func() {
			if _, err := held.PutBlob(t.Context(), strings.NewReader(content), name, int64(len(content))); err != nil {
				failures <- err
			}
		})
	}

	writers.Wait()
	close(failures)

	for err := range failures {
		t.Error(err)
	}

	if _, found, err := held.Blob(name); !found || err != nil {
		t.Errorf("after the writers: held %v, %v", found, err)
	}

	if left := held.leftovers(t); len(left) != 0 {
		t.Errorf("the writers left %v behind", left)
	}
}

func TestNoDigestNamesNoEntry(t *testing.T) {
	t.Parallel()

	held := open(t)

	var none digest.Digest

	if _, found, err := held.Blob(none); found || err != nil {
		t.Errorf("the blob with no digest: held %v, %v", found, err)
	}

	if _, found, err := held.Tree(none); found || err != nil {
		t.Errorf("the tree with no digest: held %v, %v", found, err)
	}

	if _, err := held.PutBlob(t.Context(), strings.NewReader("content"), none, 7); !errors.Is(err, store.ErrMismatch) {
		t.Errorf("content stored under no digest: %v, want ErrMismatch", err)
	}

	if _, err := held.Unpack(t.Context(), none, store.FormatTarGz, ""); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("no digest unpacked: %v, want fs.ErrNotExist", err)
	}

	if _, err := held.Executable(none, "tool"); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("an executable of no tree: %v, want fs.ErrNotExist", err)
	}
}

func TestOpenRemovesWhatADeadWriterLeft(t *testing.T) {
	t.Parallel()

	held := open(t)
	kept := held.put(t, "committed before the writer died")

	// A blob and a tree as writers leave them when they are killed.
	tree := filepath.Join(held.dir, "tmp", "tree-left", "tree", "bin")

	if err := errors.Join(
		os.WriteFile(filepath.Join(held.dir, "tmp", "blob-left"), []byte("half a file"), 0o444),
		os.MkdirAll(tree, 0o755),
		os.WriteFile(filepath.Join(tree, "tool"), []byte("half a tree"), 0o555),
		os.Chmod(tree, 0o555),
		os.Chmod(filepath.Dir(tree), 0o555),
	); err != nil {
		t.Fatal(err)
	}

	reopened := reopen(t, held.dir, held.verified)

	if left := reopened.leftovers(t); len(left) != 0 {
		t.Errorf("opening the store left %v", left)
	}

	if _, found, err := reopened.Blob(kept); !found || err != nil {
		t.Errorf("the committed blob: held %v, %v", found, err)
	}
}

func TestOpenLeavesWhatALiveWriterHolds(t *testing.T) {
	t.Parallel()

	held := open(t)
	content := "written while the store is opened again"
	name := digest.Of([]byte(content))

	source, feed := io.Pipe()
	stored := make(chan error, 1)

	go func() {
		_, err := held.PutBlob(t.Context(), source, name, int64(len(content)))
		stored <- err
	}()

	// A write to the pipe returns once the store has read it: the writer is then
	// in the middle of its blob.
	if _, err := feed.Write([]byte(content[:10])); err != nil {
		t.Fatal(err)
	}

	reopened := reopen(t, held.dir, held.verified)

	if left := reopened.leftovers(t); len(left) != 1 {
		t.Errorf("with a writer at work, the temporary directory holds %v, want its one file", left)
	}

	if _, err := feed.Write([]byte(content[10:])); err != nil {
		t.Fatal(err)
	}

	if err := errors.Join(feed.Close(), <-stored); err != nil {
		t.Fatal(err)
	}

	if _, found, err := reopened.Blob(name); !found || err != nil {
		t.Errorf("the blob written across the opening: held %v, %v", found, err)
	}
}

// everything is every file and directory under the directories, by its path.
func everything(t *testing.T, dirs ...string) []string {
	t.Helper()

	var found []string

	for _, dir := range dirs {
		err := filepath.WalkDir(dir, func(path string, _ fs.DirEntry, err error) error {
			found = append(found, path)

			return err
		})
		if err != nil {
			t.Fatal(err)
		}
	}

	return found
}

// A scratch store takes what is added to it, and none of it is ever the
// store's: not while it lasts, when the store opened again sweeps what dead
// writers left, and not once it is gone, when nothing is left of it. So it is
// where the store keeps its blobs and its trees in one directory, and where it
// keeps them in two.
func TestAScratchStoreIsGoneWithWhatItHeld(t *testing.T) {
	t.Parallel()

	for name, apart := range map[string]bool{"one directory": false, "the blobs in a directory of their own": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			base := t.TempDir()
			storetest.Writable(t, base)

			places := store.Places{
				Trees: filepath.Join(base, "store"), Blobs: filepath.Join(base, "store"),
				Verified: filepath.Join(base, "verified"),
			}
			if apart {
				places.Blobs = filepath.Join(base, "cache")
			}

			held, err := store.Open(places, store.Limits{})
			if err != nil {
				t.Fatal(err)
			}

			const before = "held before"

			kept := digest.Of([]byte(before))
			if _, err = held.PutBlob(t.Context(), strings.NewReader(before), kept, int64(len(before))); err != nil {
				t.Fatal(err)
			}

			was := everything(t, base)

			scratch, gone, err := held.Scratch(t.Context())
			if err != nil {
				t.Fatal(err)
			}

			blob, _, err := scratch.AddBlob(t.Context(), strings.NewReader(targz(t, tool()...)))
			if err != nil {
				t.Fatal(err)
			}

			tree, err := scratch.Unpack(t.Context(), blob, store.FormatTarGz, "")
			if err != nil {
				t.Fatal(err)
			}

			if _, found, looked := scratch.Blob(kept); found || looked != nil {
				t.Errorf("the scratch store holds what the store held: %v, %v", found, looked)
			}

			// Its holder is at work: the sweep of an opening leaves it.
			reopened, err := store.Open(places, store.Limits{})
			if err != nil {
				t.Fatal(err)
			}

			if _, err := scratch.Executable(tree, "tool/bin/tool"); err != nil {
				t.Errorf("the scratch store, the store opened again: %v", err)
			}

			for _, each := range []*store.Store{held, reopened} {
				if _, found, err := each.Blob(blob); found || err != nil {
					t.Errorf("the store holds a blob added to its scratch store: %v, %v", found, err)
				}

				if _, found, err := each.Tree(tree); found || err != nil {
					t.Errorf("the store holds a tree unpacked in its scratch store: %v, %v", found, err)
				}
			}

			gone()

			if is := everything(t, base); !slices.Equal(is, was) {
				t.Errorf("a scratch store that is gone left the store holding\n%s\nwant\n%s",
					strings.Join(is, "\n"), strings.Join(was, "\n"))
			}

			if _, found, err := held.Blob(kept); !found || err != nil {
				t.Errorf("the blob the store held: held %v, %v", found, err)
			}
		})
	}
}

func TestReserve(t *testing.T) {
	t.Parallel()

	held := open(t)
	wanted := digest.Of([]byte("an entry two callers want"))

	release, err := held.Reserve(t.Context(), wanted)
	if err != nil {
		t.Fatal(err)
	}

	// Another entry is nobody's business.
	other, err := held.Reserve(t.Context(), digest.Of([]byte("another entry")))
	if err != nil {
		t.Fatal(err)
	}

	other()

	second := make(chan error, 1)

	go func() {
		again, err := reopen(t, held.dir, held.verified).Reserve(t.Context(), wanted)
		if err == nil {
			again()
		}

		second <- err
	}()

	select {
	case err := <-second:
		t.Fatalf("a second caller reserved an entry that was held: %v", err)
	case <-time.After(100 * time.Millisecond):
	}

	release()

	if err := <-second; err != nil {
		t.Errorf("the second caller, once the first released: %v", err)
	}
}

func TestARestoredBlobIsCheckedBeforeUse(t *testing.T) {
	t.Parallel()

	held := open(t)
	name := held.put(t, "the bytes of a release asset")

	path, found, err := held.restored(t).Blob(name)
	if !found || err != nil {
		t.Fatalf("a restored, intact blob: held %v, %v", found, err)
	}

	// What a poisoned cache holds: other bytes under the same name.
	if err := errors.Join(os.Chmod(path, 0o644), os.WriteFile(path, []byte("other bytes"), 0o644)); err != nil {
		t.Fatal(err)
	}

	if _, found, err := held.restored(t).Blob(name); found || !errors.Is(err, store.ErrCorrupt) {
		t.Errorf("a restored, altered blob: held %v, %v; want ErrCorrupt", found, err)
	}

	if _, found, err := held.Blob(name); !found || err != nil {
		t.Errorf("the store that verified the blob itself checked it again: held %v, %v", found, err)
	}
}

func TestUnpack(t *testing.T) {
	t.Parallel()

	held := open(t)

	name, err := held.Unpack(t.Context(), held.put(t, targz(t, tool()...)), store.FormatTarGz, "")
	if err != nil {
		t.Fatal(err)
	}

	tree, found, err := held.Tree(name)
	if !found || err != nil {
		t.Fatalf("Tree = %q, %v, %v", tree, found, err)
	}

	if read, err := os.ReadFile(
		filepath.Join(tree, "tool", "bin", "tool"),
	); err != nil ||
		string(read) != "#!/bin/sh\necho tool\n" {
		t.Errorf("tool/bin/tool holds %q, %v", read, err)
	}

	if target, err := os.Readlink(
		filepath.Join(tree, "tool", "libexec", "tool"),
	); err != nil ||
		filepath.ToSlash(target) != "../bin/tool" {
		t.Errorf("tool/libexec/tool points to %q, %v", target, err)
	}

	for path, want := range map[string]fs.FileMode{
		"tool/bin/tool": 0o500,
		"tool/README":   0o400,
		"tool/bin":      0o500 | fs.ModeDir,
		".":             0o500 | fs.ModeDir,
	} {
		if mode := modeOf(t, filepath.Join(tree, path)); mode != onDisk(want) {
			t.Errorf("%s has mode %v, want %v", path, mode, want)
		}
	}

	if left := held.leftovers(t); len(left) != 0 {
		t.Errorf("Unpack left %v behind", left)
	}
}

// A link that points out of the tree is kept as written when it is named, and
// refused otherwise: naming one accepts no other.
func TestUnpackKeepsTheOutsideLinksNamed(t *testing.T) {
	t.Parallel()

	items := []item{
		{name: "tool/bin/tool", mode: 0o755, body: "#!/bin/sh\necho tool\n"},
		{name: "tool/dev/fd", kind: tar.TypeSymlink, target: "/proc/self/fd"},
		{name: "tool/up", kind: tar.TypeSymlink, target: "../../elsewhere"},
	}

	for title, pack := range map[string]struct {
		format  store.Format
		archive func(*testing.T, ...item) string
	}{
		"tar": {store.FormatTarGz, targz},
		"zip": {store.FormatZip, zipped},
	} {
		t.Run(title, func(t *testing.T) {
			t.Parallel()

			held := open(t)
			blob := held.put(t, pack.archive(t, items...))

			if name, err := held.Unpack(t.Context(), blob, pack.format, ""); !errors.Is(err, store.ErrUnsafe) {
				t.Fatalf("with no link named, Unpack = %s, %v; want %v", name, err, store.ErrUnsafe)
			}

			if name, err := held.Unpack(
				t.Context(),
				blob,
				pack.format,
				"",
				"tool/dev/fd",
			); !errors.Is(
				err,
				store.ErrUnsafe,
			) {
				t.Fatalf("with one link of two named, Unpack = %s, %v; want %v", name, err, store.ErrUnsafe)
			}

			name, err := held.Unpack(t.Context(), blob, pack.format, "", "tool/dev/fd", "tool/up", "tool/none")
			if err != nil {
				t.Fatal(err)
			}

			tree, found, err := held.Tree(name)
			if !found || err != nil {
				t.Fatalf("Tree = %q, %v, %v", tree, found, err)
			}

			for link, want := range map[string]string{"dev/fd": "/proc/self/fd", "up": "../../elsewhere"} {
				target, err := os.Readlink(filepath.Join(tree, "tool", filepath.FromSlash(link)))
				if err != nil || filepath.ToSlash(target) != want {
					t.Errorf("tool/%s points to %q, %v; want %q", link, target, err, want)
				}
			}

			if _, err := held.Executable(name, "tool/dev/fd/0"); err == nil {
				t.Error("a path through a link that leaves the tree is given as an executable")
			}

			// Read back from the disk, the links are the ones the listing has.
			if _, found, err := held.restored(t).Tree(name); !found || err != nil {
				t.Errorf("the tree, restored as it was unpacked: held %v, %v", found, err)
			}
		})
	}
}

// A tar archive's hard link is a second name for a file: the tree holds a file
// there, and is the tree of an archive that packed the content twice.
func TestUnpackAHardLink(t *testing.T) {
	t.Parallel()

	held := open(t)

	linked, err := held.Unpack(t.Context(), held.put(t, targz(t,
		item{name: "tool/bin/tool", mode: 0o755, body: "#!/bin/sh\necho tool\n"},
		item{name: "tool/bin/other", kind: tar.TypeLink, target: "tool/bin/tool"},
	)), store.FormatTarGz, "")
	if err != nil {
		t.Fatal(err)
	}

	tree, found, err := held.Tree(linked)
	if !found || err != nil {
		t.Fatalf("Tree = %q, %v, %v", tree, found, err)
	}

	other := filepath.Join(tree, "tool", "bin", "other")

	if read, readErr := os.ReadFile(other); readErr != nil || string(read) != "#!/bin/sh\necho tool\n" {
		t.Errorf("tool/bin/other holds %q, %v", read, readErr)
	}

	if mode := modeOf(t, other); mode != onDisk(0o500) {
		t.Errorf("tool/bin/other has mode %v, want an executable", mode)
	}

	copied, err := held.Unpack(t.Context(), held.put(t, targz(t,
		item{name: "tool/bin/other", mode: 0o755, body: "#!/bin/sh\necho tool\n"},
		item{name: "tool/bin/tool", mode: 0o755, body: "#!/bin/sh\necho tool\n"},
	)), store.FormatTarGz, "")
	if err != nil {
		t.Fatal(err)
	}

	if copied != linked {
		t.Errorf("the content packed twice has digest %s, and linked %s", copied, linked)
	}
}

// A tree is what an archive holds, whatever the archive: the lock's tree digest
// does not change when a publisher changes its packaging.
func TestATreeOutlivesItsBlob(t *testing.T) {
	t.Parallel()

	base := t.TempDir()
	storetest.Writable(t, base)

	places := store.Places{
		Trees:    filepath.Join(base, "data"),
		Blobs:    filepath.Join(base, "cache"),
		Verified: filepath.Join(base, "verified"),
	}

	first, err := store.Open(places, store.Limits{})
	if err != nil {
		t.Fatal(err)
	}

	blob := rig{Store: first}.put(t, targz(t, tool()...))

	name, err := first.Unpack(t.Context(), blob, store.FormatTarGz, "")
	if err != nil {
		t.Fatal(err)
	}

	for kind, dir := range map[string]string{"blobs": places.Blobs, "trees": places.Trees} {
		if _, missing := os.Stat(filepath.Join(dir, kind)); missing != nil {
			t.Errorf("no %s in %s: %v", kind, dir, missing)
		}
	}

	if _, missing := os.Stat(filepath.Join(places.Trees, "blobs")); missing == nil {
		t.Error("the blobs are with the trees, and were given a place of their own")
	}

	// The cache is emptied, and nothing records that this store checked the tree.
	if err = os.RemoveAll(places.Blobs); err != nil {
		t.Fatal(err)
	}

	places.Verified = filepath.Join(base, "verified-again")

	second, err := store.Open(places, store.Limits{})
	if err != nil {
		t.Fatal(err)
	}

	if _, kept, failed := second.Blob(blob); kept || failed != nil {
		t.Errorf("Blob = %v, %v after the cache was emptied; want not held", kept, failed)
	}

	tree, held, err := second.Tree(name)
	if !held || err != nil {
		t.Fatalf("Tree = %q, %v, %v after the cache was emptied", tree, held, err)
	}

	if _, err = second.Executable(name, "tool/bin/tool"); err != nil {
		t.Errorf("Executable: %v", err)
	}
}

func TestEveryFormatOfOneContentIsOneTree(t *testing.T) {
	t.Parallel()

	held := open(t)

	want, err := held.Unpack(t.Context(), held.put(t, targz(t, tool()...)), store.FormatTarGz, "")
	if err != nil {
		t.Fatal(err)
	}

	// Go writes no bzip2: this is tool() as bzip2 wrote it.
	bzipped, err := os.ReadFile(filepath.Join("testdata", "tool.tar.bz2"))
	if err != nil {
		t.Fatal(err)
	}

	for format, archive := range map[store.Format]string{
		store.FormatTarXz:  tarred(t, xz.NewWriter, tool()...),
		store.FormatTarZst: tarred(t, zstd.NewWriter, tool()...),
		store.FormatTarBz2: string(bzipped),
		store.FormatZip:    zipped(t, tool()...),
	} {
		if !format.Known() {
			t.Errorf("%s is not known", format)
		}

		got, err := held.Unpack(t.Context(), held.put(t, archive), format, "")
		if err != nil || got != want {
			t.Errorf("%s: Unpack = %s, %v; want the tree of the same content as tar.gz, %s", format, got, err, want)
		}

		// One format's bytes are not another's.
		for _, other := range []store.Format{
			store.FormatTarGz, store.FormatTarXz, store.FormatTarZst, store.FormatTarBz2, store.FormatZip,
		} {
			if other == format {
				continue
			}

			if name, err := held.Unpack(
				t.Context(),
				held.put(t, archive),
				other,
				"",
			); !errors.Is(
				err,
				store.ErrUnsupported,
			) {
				t.Errorf("%s read as %s: Unpack = %s, %v; want ErrUnsupported", format, other, name, err)
			}
		}
	}

	if left := held.leftovers(t); len(left) != 0 {
		t.Errorf("unpacking left %v behind", left)
	}
}

func TestUnpackRefusesAZip(t *testing.T) {
	t.Parallel()

	for title, test := range map[string]struct {
		items  []item
		limits store.Limits
		want   error
	}{
		"a path that climbs out":  {[]item{{name: "../outside"}}, store.Limits{}, store.ErrUnsafe},
		"a path with a backslash": {[]item{{name: `tool\tool.exe`}}, store.Limits{}, store.ErrUnsafe},
		"a link that climbs out": {
			[]item{{name: "sh", kind: tar.TypeSymlink, target: "../sh"}}, store.Limits{}, store.ErrUnsafe,
		},
		"a file under a link": {
			[]item{{name: "bin", kind: tar.TypeSymlink, target: "sbin"}, {name: "bin/tool"}},
			store.Limits{},
			store.ErrUnsafe,
		},
		"a pipe":              {[]item{{name: "pipe", kind: tar.TypeFifo}}, store.Limits{}, store.ErrUnsupported},
		"the same file twice": {[]item{{name: "tool"}, {name: "tool"}}, store.Limits{}, store.ErrUnsupported},
		"nothing at all":      {nil, store.Limits{}, store.ErrUnsupported},
		"an entry too many":   {tool(), store.Limits{TreeEntries: len(tool()) - 1}, store.ErrTooLarge},
		"more bytes than allowed": {
			[]item{{name: "a", body: strings.Repeat("\x00", 1<<16)}, {name: "b", body: strings.Repeat("\x00", 1<<16)}},
			store.Limits{TreeBytes: 1<<17 - 1},
			store.ErrTooLarge,
		},
	} {
		t.Run(title, func(t *testing.T) {
			t.Parallel()

			held := openWithin(t, test.limits)

			name, err := held.Unpack(t.Context(), held.put(t, zipped(t, test.items...)), store.FormatZip, "")
			if !errors.Is(err, test.want) {
				t.Fatalf("Unpack = %s, %v; want %v", name, err, test.want)
			}

			if left := held.leftovers(t); len(left) != 0 {
				t.Errorf("the refused archive left %v behind", left)
			}
		})
	}

	// Exactly what it holds is allowed.
	held := openWithin(t, store.Limits{TreeBytes: 1 << 17})

	exact := zipped(
		t,
		item{name: "a", body: strings.Repeat("\x00", 1<<16)},
		item{name: "b", body: strings.Repeat("\x00", 1<<16)},
	)
	if name, err := held.Unpack(t.Context(), held.put(t, exact), store.FormatZip, ""); err != nil {
		t.Errorf("a zip of exactly the bytes allowed: Unpack = %s, %v", name, err)
	}
}

// The listing is written out here from the package's documentation, not through
// the package: a change of the format changes every tree's digest, and must fail
// here.
func TestATreesDigestIsItsListings(t *testing.T) {
	t.Parallel()

	held := open(t)

	name, err := held.Unpack(t.Context(), held.put(t, targz(t, tool()...)), store.FormatTarGz, "")
	if err != nil {
		t.Fatal(err)
	}

	listing := "f\t-\t" + digest.Of([]byte("read me\n")).String() + "\t\"tool/README\"\n" +
		"f\tx\t" + digest.Of([]byte("#!/bin/sh\necho tool\n")).String() + "\t\"tool/bin/tool\"\n" +
		"l\t\"../bin/tool\"\t\"tool/libexec/tool\"\n"

	if want := digest.Of([]byte(listing)); name != want {
		t.Errorf("the tree's digest is %s, want %s, the digest of\n%s", name, want, listing)
	}
}

func TestATreesDigestIsOfWhatItHolds(t *testing.T) {
	t.Parallel()

	held := open(t)

	digestOf := func(items ...item) digest.Digest {
		t.Helper()

		name, err := held.Unpack(t.Context(), held.put(t, targz(t, items...)), store.FormatTarGz, "")
		if err != nil {
			t.Fatal(err)
		}

		return name
	}

	reference := digestOf(tool()...)

	// The same content, packed otherwise: no directory entries, another order,
	// other dates and permissions, names with a leading "./".
	repacked := digestOf(
		item{name: "./", kind: tar.TypeDir, mode: 0o700},
		item{name: "./tool/libexec/tool", kind: tar.TypeSymlink, target: "../bin/tool", modified: time.Unix(1, 0)},
		item{name: "./tool/README", mode: 0o600, body: "read me\n", modified: time.Unix(2, 0)},
		item{name: "./tool/bin/tool", mode: 0o700, body: "#!/bin/sh\necho tool\n", modified: time.Unix(3, 0)},
		item{name: "./tool/empty/", kind: tar.TypeDir, mode: 0o700},
	)

	if repacked != reference {
		t.Errorf("the same content packed otherwise has digest %s, not %s", repacked, reference)
	}

	for title, change := range map[string]func(items []item){
		"a file's content":    func(items []item) { items[2].body = "read me!\n" },
		"a file's executable": func(items []item) { items[1].mode = 0o644 },
		"a file's path":       func(items []item) { items[2].name = "tool/README.md" },
		"a link's target":     func(items []item) { items[3].target = "../bin/other" },
	} {
		changed := tool()
		change(changed)

		if digestOf(changed...) == reference {
			t.Errorf("changing %s left the digest unchanged", title)
		}
	}

	added := append(tool(), item{name: "tool/extra", body: ""})
	if digestOf(added...) == reference {
		t.Error("adding an empty file left the digest unchanged")
	}
}

func TestUnpackRefuses(t *testing.T) {
	t.Parallel()

	for title, test := range map[string]struct {
		items []item
		want  error
	}{
		"a path that climbs out":      {[]item{{name: "../outside"}}, store.ErrUnsafe},
		"a path that climbs, deeper":  {[]item{{name: "tool/../../outside"}}, store.ErrUnsafe},
		"an absolute path":            {[]item{{name: "/etc/passwd"}}, store.ErrUnsafe},
		"a path with a backslash":     {[]item{{name: `tool\bin\tool`}}, store.ErrUnsafe},
		"a path that is not clean":    {[]item{{name: "tool//bin/./tool"}}, store.ErrUnsafe},
		"a directory above the tree":  {[]item{{name: "../", kind: tar.TypeDir}}, store.ErrUnsafe},
		"a link to an absolute path":  {[]item{{name: "sh", kind: tar.TypeSymlink, target: "/bin/sh"}}, store.ErrUnsafe},
		"a link that climbs out":      {[]item{{name: "bin/sh", kind: tar.TypeSymlink, target: "../../sh"}}, store.ErrUnsafe},
		"a link to nothing":           {[]item{{name: "sh", kind: tar.TypeSymlink}}, store.ErrUnsafe},
		"a file under a link":         {[]item{{name: "bin", kind: tar.TypeSymlink, target: "sbin"}, {name: "bin/tool"}}, store.ErrUnsafe},
		"a file under a file":         {[]item{{name: "bin"}, {name: "bin/tool"}}, store.ErrUnsafe},
		"a hard link to nothing":      {[]item{{name: "other", kind: tar.TypeLink, target: "tool"}}, store.ErrUnsupported},
		"a hard link to what follows": {[]item{{name: "other", kind: tar.TypeLink, target: "tool"}, {name: "tool"}}, store.ErrUnsupported},
		"a hard link to a link":       {[]item{{name: "tool"}, {name: "sh", kind: tar.TypeSymlink, target: "tool"}, {name: "other", kind: tar.TypeLink, target: "sh"}}, store.ErrUnsupported},
		"a hard link to a directory":  {[]item{{name: "bin/", kind: tar.TypeDir}, {name: "bin/tool"}, {name: "other", kind: tar.TypeLink, target: "bin"}}, store.ErrUnsupported},
		"a hard link that climbs out": {[]item{{name: "tool"}, {name: "other", kind: tar.TypeLink, target: "../tool"}}, store.ErrUnsafe},
		"a hard link over a file":     {[]item{{name: "tool"}, {name: "other"}, {name: "other", kind: tar.TypeLink, target: "tool"}}, store.ErrUnsupported},
		"a device":                    {[]item{{name: "null", kind: tar.TypeChar}}, store.ErrUnsupported},
		"a pipe":                      {[]item{{name: "pipe", kind: tar.TypeFifo}}, store.ErrUnsupported},
		"the same file twice":         {[]item{{name: "tool"}, {name: "tool"}}, store.ErrUnsupported},
		"a link over a file":          {[]item{{name: "tool"}, {name: "tool", kind: tar.TypeSymlink, target: "other"}}, store.ErrUnsupported},
		"directories and nothing in":  {[]item{{name: "tool/", kind: tar.TypeDir}}, store.ErrUnsupported},
		"nothing at all":              {nil, store.ErrUnsupported},
	} {
		t.Run(title, func(t *testing.T) {
			t.Parallel()

			held := open(t)

			if name, err := held.Unpack(t.Context(),
				held.put(t, targz(t, test.items...)),
				store.FormatTarGz,
				"",
			); !errors.Is(
				err,
				test.want,
			) {
				t.Fatalf("Unpack = %s, %v; want %v", name, err, test.want)
			}

			if left := held.leftovers(t); len(left) != 0 {
				t.Errorf("the refused archive left %v behind", left)
			}
		})
	}
}

func TestUnpackHoldsAnArchiveToTheLimits(t *testing.T) {
	t.Parallel()

	archive := targz(t, tool()...)

	uncompressed, err := gzip.NewReader(strings.NewReader(archive))
	if err != nil {
		t.Fatal(err)
	}

	// What the archive decompresses to, and how many entries tool() has.
	size, err := io.Copy(io.Discard, uncompressed)
	if err != nil {
		t.Fatal(err)
	}

	entries := len(tool())

	for title, test := range map[string]struct {
		limits store.Limits
		want   error
	}{
		"exactly its size":      {store.Limits{TreeBytes: size}, nil},
		"a byte under its size": {store.Limits{TreeBytes: size - 1}, store.ErrTooLarge},
		"exactly its entries":   {store.Limits{TreeEntries: entries}, nil},
		"an entry under":        {store.Limits{TreeEntries: entries - 1}, store.ErrTooLarge},
		"the defaults":          {store.Limits{}, nil},
	} {
		t.Run(title, func(t *testing.T) {
			t.Parallel()

			held := openWithin(t, test.limits)

			name, err := held.Unpack(t.Context(), held.put(t, archive), store.FormatTarGz, "")
			if !errors.Is(err, test.want) {
				t.Fatalf("Unpack = %s, %v; want %v", name, err, test.want)
			}

			if _, found, heldErr := held.Tree(name); found != (test.want == nil) || heldErr != nil {
				t.Errorf("the tree: held %v, %v", found, heldErr)
			}

			if left := held.leftovers(t); len(left) != 0 {
				t.Errorf("unpacking left %v behind", left)
			}
		})
	}
}

func TestUnpackRefusesAnArchiveThatUnpacksWithoutEnd(t *testing.T) {
	t.Parallel()

	// A megabyte of one byte is a kilobyte of archive.
	bomb := targz(t, item{name: "tool", body: strings.Repeat("\x00", 1<<20)})
	if len(bomb) > 1<<14 {
		t.Fatalf("the archive is %d bytes: not the small one this test is about", len(bomb))
	}

	held := openWithin(t, store.Limits{TreeBytes: 1 << 16})

	if name, err := held.Unpack(
		t.Context(),
		held.put(t, bomb),
		store.FormatTarGz,
		"",
	); !errors.Is(
		err,
		store.ErrTooLarge,
	) {
		t.Fatalf("Unpack = %s, %v; want ErrTooLarge", name, err)
	}

	if left := held.leftovers(t); len(left) != 0 {
		t.Errorf("the refused archive left %v behind", left)
	}
}

func TestUnpackRefusesWhatIsNotAnArchive(t *testing.T) {
	t.Parallel()

	held := open(t)

	var gzipped bytes.Buffer

	compressed := gzip.NewWriter(&gzipped)
	if _, err := compressed.Write([]byte(strings.Repeat("not a tar archive", 100))); err != nil {
		t.Fatal(err)
	}

	if err := compressed.Close(); err != nil {
		t.Fatal(err)
	}

	for title, test := range map[string]struct {
		blob   digest.Digest
		format store.Format
		file   string
	}{
		"not gzip":               {held.put(t, "plain bytes"), store.FormatTarGz, ""},
		"gzip, not tar":          {held.put(t, gzipped.String()), store.FormatTarGz, ""},
		"an unknown format":      {held.put(t, "plain bytes"), store.Format("rar"), ""},
		"a file with no name":    {held.put(t, "plain bytes"), store.FormatNone, ""},
		"a file named elsewhere": {held.put(t, "plain bytes"), store.FormatNone, "../tool"},
	} {
		if name, err := held.Unpack(t.Context(),
			test.blob,
			test.format,
			test.file,
		); !errors.Is(err, store.ErrUnsupported) &&
			!errors.Is(err, store.ErrUnsafe) {
			t.Errorf("%s: Unpack = %s, %v; want ErrUnsupported or ErrUnsafe", title, name, err)
		}
	}

	if name, err := held.Unpack(t.Context(),
		digest.Of([]byte("never stored")),
		store.FormatTarGz,
		"",
	); !errors.Is(
		err,
		fs.ErrNotExist,
	) {
		t.Errorf("a blob the store does not hold: Unpack = %s, %v; want fs.ErrNotExist", name, err)
	}

	if left := held.leftovers(t); len(left) != 0 {
		t.Errorf("the refused blobs left %v behind", left)
	}
}

func TestUnpackAFileThatIsTheTool(t *testing.T) {
	t.Parallel()

	held := open(t)

	name, err := held.Unpack(t.Context(), held.put(t, "the executable itself"), store.FormatNone, "tool-linux-amd64")
	if err != nil {
		t.Fatal(err)
	}

	tree, _, err := held.Tree(name)
	if err != nil {
		t.Fatal(err)
	}

	if mode := modeOf(t, filepath.Join(tree, "tool-linux-amd64")); mode != onDisk(0o500) {
		t.Errorf("the tool has mode %v, want an executable, read-only file", mode)
	}

	if !store.FormatNone.Known() || !store.FormatTarGz.Known() || store.Format("rar").Known() {
		t.Error("Known does not say what Unpack takes")
	}
}

func TestARestoredTreeIsCheckedBeforeUse(t *testing.T) {
	t.Parallel()

	// What is done to a tree, and what the refusal ends with: what differs,
	// and nothing after it. A listing that is not the tree's is refused before
	// the tree is read, in words of its own.
	type alteration struct {
		alter func(t *testing.T, tree string)
		ends  string
		says  string
	}

	alterations := map[string]alteration{
		"a file altered": {
			alter: func(t *testing.T, tree string) {
				t.Helper()
				rewrite(t, filepath.Join(tree, "tool", "bin", "tool"), "#!/bin/sh\necho other\n", 0o555)
			},
			ends: `: "tool/bin/tool" has the content ` + digest.Of([]byte("#!/bin/sh\necho other\n")).String() +
				`, and the listing says ` + digest.Of([]byte("#!/bin/sh\necho tool\n")).String(),
		},
		"a file no longer executable": {
			alter: func(t *testing.T, tree string) {
				t.Helper()
				rewrite(t, filepath.Join(tree, "tool", "bin", "tool"), "#!/bin/sh\necho tool\n", 0o444)
			},
			ends: `: "tool/bin/tool" is not executable, and the listing says it is`,
		},
		"a file now executable": {
			alter: func(t *testing.T, tree string) {
				t.Helper()
				rewrite(t, filepath.Join(tree, "tool", "README"), "read me\n", 0o555)
			},
			ends: `: "tool/README" is executable, and the listing says it is not`,
		},
		"a file added": {
			alter: func(t *testing.T, tree string) {
				t.Helper()
				rewrite(t, filepath.Join(tree, "tool", "bin", "extra"), "", 0o555)
			},
			ends: `: "tool/bin/extra" is not in the listing`,
		},
		"a file removed": {
			alter: func(t *testing.T, tree string) {
				t.Helper()
				remove(t, filepath.Join(tree, "tool", "README"))
			},
			ends: `: "tool/README" is missing`,
		},
		"a link retargeted": {
			alter: func(t *testing.T, tree string) {
				t.Helper()
				remove(t, filepath.Join(tree, "tool", "libexec", "tool"))

				if err := os.Symlink("/bin/sh", filepath.Join(tree, "tool", "libexec", "tool")); err != nil {
					t.Fatal(err)
				}
			},
			ends: `: "tool/libexec/tool" is a link to "/bin/sh", and the listing says to "../bin/tool"`,
		},
		"a link that is now a file": {
			alter: func(t *testing.T, tree string) {
				t.Helper()
				rewrite(t, filepath.Join(tree, "tool", "libexec", "tool"), "#!/bin/sh\necho tool\n", 0o555)
			},
			ends: `: "tool/libexec/tool" is a file, and the listing says a link to "../bin/tool"`,
		},
		"a file that is now a link": {
			alter: func(t *testing.T, tree string) {
				t.Helper()
				remove(t, filepath.Join(tree, "tool", "README"))

				if err := os.Symlink("bin/tool", filepath.Join(tree, "tool", "README")); err != nil {
					t.Fatal(err)
				}
			},
			ends: `: "tool/README" is a link to "bin/tool", and the listing says a file`,
		},
		"more than one entry changed": {
			alter: func(t *testing.T, tree string) {
				t.Helper()
				remove(t, filepath.Join(tree, "tool", "README"))
				rewrite(t, filepath.Join(tree, "tool", "bin", "extra"), "", 0o555)
				rewrite(t, filepath.Join(tree, "tool", "zz"), "", 0o444)
			},
			ends: `: "tool/README" is missing, the first of 3 entries that differ`,
		},
		"the listing altered to match": {
			alter: func(t *testing.T, tree string) {
				t.Helper()
				rewrite(t, filepath.Join(tree, "tool", "README"), "", 0o444)
				rewrite(
					t,
					filepath.Join(filepath.Dir(tree), "listing"),
					"f\t-\t"+digest.Of(nil).String()+"\t\"tool/README\"\n",
					0o444,
				)
			},
			says: "the listing of the tree at ",
		},
		"the listing gone": {
			alter: func(t *testing.T, tree string) {
				t.Helper()
				remove(t, filepath.Join(filepath.Dir(tree), "listing"))
			},
			says: " has no listing: ",
		},
	}

	for title, altered := range alterations {
		t.Run(title, func(t *testing.T) {
			t.Parallel()

			if runtime.GOOS == "windows" && strings.Contains(title, "executable") {
				t.Skip("Windows keeps no executable bit to take away or to give")
			}

			held := open(t)

			name, err := held.Unpack(t.Context(), held.put(t, targz(t, tool()...)), store.FormatTarGz, "")
			if err != nil {
				t.Fatal(err)
			}

			tree, found, err := held.restored(t).Tree(name)
			if !found || err != nil {
				t.Fatalf("a restored, intact tree: held %v, %v", found, err)
			}

			altered.alter(t, tree)

			_, found, err = held.restored(t).Tree(name)
			if found || !errors.Is(err, store.ErrCorrupt) {
				t.Fatalf("a restored tree with %s: held %v, %v; want ErrCorrupt", title, found, err)
			}

			if said := err.Error(); !strings.HasSuffix(said, altered.ends) || !strings.Contains(said, altered.says) {
				t.Errorf("a restored tree with %s: %v; want it to end with %q and to say %q",
					title, err, altered.ends, altered.says)
			}
		})
	}
}

// onDisk is the mode a file system reports for what the store sealed with
// mode: Windows keeps one bit, read-only, and reports it for everyone.
func onDisk(mode fs.FileMode) fs.FileMode {
	switch {
	case runtime.GOOS != "windows":
		return mode
	case mode.IsDir():
		return fs.ModeDir | 0o555
	default:
		return 0o444
	}
}

func modeOf(t *testing.T, path string) fs.FileMode {
	t.Helper()

	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}

	return info.Mode()
}

// rewrite replaces a file of a read-only tree.
func rewrite(t *testing.T, path, content string, mode fs.FileMode) {
	t.Helper()

	if err := os.Chmod(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}

	_ = os.Remove(path)

	if err := os.WriteFile(path, []byte(content), mode); err != nil {
		t.Fatal(err)
	}
}

// remove deletes a file of a read-only tree.
func remove(t *testing.T, path string) {
	t.Helper()

	if err := errors.Join(os.Chmod(filepath.Dir(path), 0o755), os.Remove(path)); err != nil {
		t.Fatal(err)
	}
}

func TestAddBlob(t *testing.T) {
	t.Parallel()

	held := open(t)
	content := "bytes nobody announced"

	name, size, err := held.AddBlob(t.Context(), strings.NewReader(content))
	if err != nil {
		t.Fatal(err)
	}

	if name != digest.Of([]byte(content)) || size != int64(len(content)) {
		t.Errorf("AddBlob = %s, %d", name, size)
	}

	if _, found, err := held.Blob(name); !found || err != nil {
		t.Errorf("after AddBlob: held %v, %v", found, err)
	}

	if again, _, err := held.AddBlob(t.Context(), strings.NewReader(content)); again != name || err != nil {
		t.Errorf("a second AddBlob = %s, %v", again, err)
	}

	if left := held.leftovers(t); len(left) != 0 {
		t.Errorf("AddBlob left %v behind", left)
	}
}

func TestExecutable(t *testing.T) {
	t.Parallel()

	held := open(t)

	items := append(tool(),
		item{name: "tool/escape", kind: tar.TypeSymlink, target: "/bin/sh"},
		item{name: "tool/self", kind: tar.TypeSymlink, target: "."},
	)

	name, err := held.Unpack(t.Context(), held.put(t, targz(t, items...)), store.FormatTarGz, "", "tool/escape")
	if err != nil {
		t.Fatal(err)
	}

	tree, _, err := held.Tree(name)
	if err != nil {
		t.Fatal(err)
	}

	for file, want := range map[string]string{
		"tool/bin/tool":     filepath.Join(tree, "tool", "bin", "tool"),
		"tool/libexec/tool": filepath.Join(tree, "tool", "libexec", "tool"),
	} {
		if path, err := held.Executable(name, file); path != want || err != nil {
			t.Errorf("Executable(%q) = %q, %v; want %q", file, path, err, want)
		}
	}

	// tool/escape is a link the entry accepted as it is, and leads out of the
	// tree: following it must fail, not reach the host's shell.
	for _, file := range []string{"tool/README", "tool/bin", "tool/missing", "tool/escape", "../outside"} {
		// Nothing marks what runs on Windows: there a regular file does.
		if runtime.GOOS == "windows" && file == "tool/README" {
			continue
		}

		if path, err := held.Executable(name, file); err == nil {
			t.Errorf("Executable(%q) = %q, want an error", file, path)
		}
	}

	if path, err := held.Executable(digest.Of([]byte("no such tree")), "tool"); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("Executable of a tree the store does not hold = %q, %v", path, err)
	}

	// An archive made on Windows marks nothing executable: a file of a tree
	// for Windows runs without the mark, and nothing else of it does.
	if path, err := held.Runnable(name, "tool/README", "windows"); err != nil {
		t.Errorf("Runnable(tool/README) for Windows = %q, %v", path, err)
	}

	for _, file := range []string{"tool/bin", "tool/missing", "tool/escape"} {
		if path, err := held.Runnable(name, file, "windows"); err == nil {
			t.Errorf("Runnable(%q) for Windows = %q, want an error", file, path)
		}
	}

	if runtime.GOOS != "windows" {
		if path, err := held.Runnable(name, "tool/README", "linux"); err == nil {
			t.Errorf("Runnable(tool/README) for Linux = %q, want an error", path)
		}
	}
}

func TestExecutablesAreTheFilesMarkedSo(t *testing.T) {
	t.Parallel()

	held := open(t)

	name, err := held.Unpack(t.Context(), held.put(t, targz(t, tool()...)), store.FormatTarGz, "")
	if err != nil {
		t.Fatal(err)
	}

	marked, err := held.Executables(name)
	if err != nil || !slices.Equal(marked, []string{"tool/bin/tool"}) {
		t.Errorf("Executables = %q, %v", marked, err)
	}

	if _, err := held.Executables(digest.Of([]byte("no such tree"))); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("Executables of a tree the store does not hold: %v", err)
	}
}

func TestPrune(t *testing.T) {
	t.Parallel()

	held := open(t)

	archive := held.put(t, targz(t, tool()...))
	kept := held.put(t, "kept")
	loose := held.put(t, "nobody's")

	tree, err := held.Unpack(t.Context(), archive, store.FormatTarGz, "")
	if err != nil {
		t.Fatal(err)
	}

	later := time.Now().Add(time.Hour)
	keep := map[digest.Digest]bool{kept: true}

	// What was committed since the moment given is spared: its writer may not
	// have said yet what it is for.
	if spared, failed := held.Prune(t.Context(),
		keep,
		time.Now().Add(-time.Hour),
		false,
	); failed != nil ||
		spared != (store.Pruned{}) {
		t.Errorf("Prune of entries just committed = %+v, %v; want nothing removed", spared, failed)
	}

	would, err := held.Prune(t.Context(), keep, later, true)
	if err != nil || would.Trees != 1 || would.Blobs != 2 || would.Bytes == 0 {
		t.Errorf("Prune, dry = %+v, %v; want a tree and two blobs", would, err)
	}

	if _, found, failed := held.Tree(tree); !found || failed != nil {
		t.Errorf("a dry pruning removed the tree: %v, %v", found, failed)
	}

	removed, err := held.Prune(t.Context(), keep, later, false)
	if err != nil || removed != would {
		t.Errorf("Prune = %+v, %v; want %+v", removed, err, would)
	}

	if _, found, failed := held.Tree(tree); found || failed != nil {
		t.Errorf("the tree after pruning: held %v, %v", found, failed)
	}

	for name, gone := range map[string]digest.Digest{"the archive": archive, "a blob nobody named": loose} {
		if _, found, failed := held.Blob(gone); found || failed != nil {
			t.Errorf("%s after pruning: held %v, %v", name, found, failed)
		}
	}

	if _, found, failed := held.Blob(kept); !found || failed != nil {
		t.Errorf("the blob kept: held %v, %v", found, failed)
	}

	if left := held.leftovers(t); len(left) != 0 {
		t.Errorf("pruning left %v behind", left)
	}

	// What was removed is made again as if it had never been.
	again, err := held.Unpack(t.Context(), held.put(t, targz(t, tool()...)), store.FormatTarGz, "")
	if err != nil || again != tree {
		t.Errorf("Unpack after pruning = %v, %v; want %v", again, err, tree)
	}

	// A store restored from elsewhere checks what it holds: a removed entry
	// left no record that it was.
	if _, found, failed := held.restored(t).Tree(tree); !found || failed != nil {
		t.Errorf("the tree made again, seen by another root: held %v, %v", found, failed)
	}
}

// A store is its directories whatever their names hold: a pruning of one whose
// path is a file pattern is of that store, never of the stores that pattern
// would match.
func TestPruneIsOfTheStoreItIsOf(t *testing.T) {
	t.Parallel()

	base := t.TempDir()
	storetest.Writable(t, base)

	at := func(name string) rig {
		return reopen(t, filepath.Join(base, name, "store"), filepath.Join(base, name, "verified"))
	}

	held := at("r1")
	blob := held.put(t, "another store's")

	tree, err := held.Unpack(t.Context(), held.put(t, targz(t, tool()...)), store.FormatTarGz, "")
	if err != nil {
		t.Fatal(err)
	}

	later := time.Now().Add(time.Hour)

	for _, name := range []string{"r[0-9]", "r[x"} {
		for _, dry := range []bool{true, false} {
			if removed, failed := at(name).Prune(t.Context(), nil, later, dry); failed != nil ||
				removed != (store.Pruned{}) {
				t.Errorf("Prune of the store %s, which holds nothing, dry %v = %+v, %v; want nothing removed",
					name, dry, removed, failed)
			}
		}
	}

	if _, found, failed := held.Blob(blob); !found || failed != nil {
		t.Errorf("the blob of the store beside: held %v, %v", found, failed)
	}

	if _, found, failed := held.Tree(tree); !found || failed != nil {
		t.Errorf("the tree of the store beside: held %v, %v", found, failed)
	}

	// A file where the store keeps directories is no entry, and not the
	// store's to remove.
	stray := filepath.Join(held.dir, "blobs", "stray")
	if failed := os.WriteFile(stray, nil, 0o600); failed != nil {
		t.Fatal(failed)
	}

	removed, err := held.Prune(t.Context(), nil, later, false)
	if err != nil || removed.Trees != 1 || removed.Blobs != 2 {
		t.Errorf("Prune of the store itself = %+v, %v; want its tree and its two blobs", removed, err)
	}

	if _, gone := os.Lstat(stray); gone != nil {
		t.Errorf("a file beside the store's directories after a pruning: %v", gone)
	}
}

// An entry the system will not let go of stays as it was, checked, and the
// pruning removes the rest: it does not stop there with the store half pruned.
func TestPruneLeavesWhatTheSystemHolds(t *testing.T) {
	t.Parallel()

	held := open(t)

	var (
		names [2]digest.Digest
		paths [2]string
	)

	for index, body := range []string{"#!/bin/sh\necho one\n", "#!/bin/sh\necho two\n"} {
		archive := held.put(t, targz(t, item{name: "tool/bin/tool", mode: 0o755, body: body}))

		name, err := held.Unpack(t.Context(), archive, store.FormatTarGz, "")
		if err != nil {
			t.Fatal(err)
		}

		path, _, err := held.Tree(name)
		if err != nil {
			t.Fatal(err)
		}

		names[index], paths[index] = name, filepath.Dir(path)
	}

	// The one a pruning comes to first, so that the other is past it.
	stays, goes := 0, 1
	if paths[1] < paths[0] {
		stays, goes = 1, 0
	}

	before, err := os.Lstat(paths[stays])
	if err != nil {
		t.Fatal(err)
	}

	release := storetest.Hold(t, paths[stays])
	later := time.Now().Add(time.Hour)

	removed, err := held.Prune(t.Context(), nil, later, false)
	if !errors.Is(err, store.ErrLeft) || !strings.Contains(err.Error(), names[stays].String()) {
		t.Errorf("Prune with a tree the system holds: %v; want %v, naming %s", err, store.ErrLeft, names[stays])
	}

	if removed.Trees != 1 || removed.Blobs != 2 || removed.Bytes == 0 {
		t.Errorf("Prune with a tree the system holds removed %+v; want the other tree and both downloads", removed)
	}

	release()

	if _, found, failed := held.Tree(names[goes]); found || failed != nil {
		t.Errorf("the tree nothing held, after pruning: held %v, %v", found, failed)
	}

	if after, failed := os.Lstat(paths[stays]); failed != nil || after.Mode() != before.Mode() {
		t.Errorf("the tree the system held is not as it was: %v, %v; want %v", after, failed, before.Mode())
	}

	if left := held.leftovers(t); len(left) != 0 {
		t.Errorf("pruning left %v behind", left)
	}

	// Still recorded as checked: the store does not read it again, and so does
	// not see it altered.
	file := filepath.Join(paths[stays], "tree", "tool", "bin", "tool")
	if err = errors.Join(
		os.Chmod(filepath.Dir(file), 0o755), os.Chmod(file, 0o644), os.WriteFile(file, []byte("other bytes"), 0o644),
	); err != nil {
		t.Fatal(err)
	}

	if _, found, failed := held.Tree(names[stays]); !found || failed != nil {
		t.Errorf("the tree left, which the store had checked, was checked again: held %v, %v", found, failed)
	}

	// Let go of, it is removed like any other.
	removed, err = held.Prune(t.Context(), nil, later, false)
	if err != nil || removed.Trees != 1 || removed.Blobs != 0 {
		t.Errorf("Prune once the system let go = %+v, %v; want the tree", removed, err)
	}
}

// Links that each read as inside the tree are followed together: one that
// leaves through another is refused, like one that leaves by itself.
func TestUnpackRefusesLinksThatLeaveTogether(t *testing.T) {
	t.Parallel()

	tool := item{name: "tool/bin/tool", mode: 0o755, body: "#!/bin/sh\necho tool\n"}
	link := func(name, target string) item { return item{name: name, kind: tar.TypeSymlink, target: target} }

	for title, links := range map[string][]item{
		"through a link to the parent":   {link("tool/d/b", ".."), link("tool/c", "d/b/../..")},
		"to a file beside the tree":      {link("d/b", ".."), link("e", "d/b/../listing")},
		"through a link two levels up":   {link("p/q/r", "../.."), link("far", "p/q/r/../../..")},
		"written before the one it uses": {link("c", "d/b/.."), link("d/b", "..")},
		"through a link accepted as is":  {link("tool/dev/fd", "/proc/self/fd"), link("tool/zero", "dev/fd/0")},
		"round and round":                {link("a", "b"), link("b", "a")},
	} {
		for format, archive := range map[store.Format]func(*testing.T, ...item) string{
			store.FormatTarGz: targz, store.FormatZip: zipped,
		} {
			held := open(t)
			blob := held.put(t, archive(t, append([]item{tool}, links...)...))

			if name, err := held.Unpack(
				t.Context(),
				blob,
				format,
				"",
				"tool/dev/fd",
			); !errors.Is(
				err,
				store.ErrUnsafe,
			) {
				t.Errorf("%s (%s): Unpack = %s, %v; want %v", title, format, name, err, store.ErrUnsafe)
			}
		}
	}

	// Where the disk takes two names for one, the names alone do not say
	// where a link leads: it is refused there, and leads nowhere elsewhere.
	for title, links := range map[string][]item{
		"through a directory in another case": {link("D/b", ".."), link("c", "d/b/..")},
		"through a link in another case":      {link("d/B", ".."), link("c", "d/b/..")},
		"through another form of a name":      {link("\u00e9/b", ".."), link("c", "e\u0301/b/..")},
		"to a name that is not there yet":     {link("D/b", ".."), link("c", "d/b/../later")},
	} {
		held := open(t)
		blob := held.put(t, targz(t, append([]item{tool}, links...)...))

		name, err := held.Unpack(t.Context(), blob, store.FormatTarGz, "")
		if errors.Is(err, store.ErrUnsafe) {
			continue
		}

		tree, _, _ := held.Tree(name)

		// What the link would reach once somebody makes it.
		beside := filepath.Dir(tree)
		if madeErr := errors.Join(
			os.Chmod(beside, 0o700),
			os.WriteFile(filepath.Join(beside, "later"), nil, 0o600),
		); madeErr != nil {
			t.Fatal(madeErr)
		}

		if _, statErr := os.Stat(filepath.Join(tree, "c")); err != nil || statErr == nil {
			t.Errorf("%s: Unpack = %v, and the link leads to a file (%v); want it refused, or leading nowhere",
				title, err, statErr)
		}
	}

	// Links that stay inside, however they get there, are the tree's.
	held := open(t)
	blob := held.put(t, targz(t, tool,
		link("tool/current", "bin"), link("tool/run", "current/tool"), link("tool/bin/up", ".."),
		link("tool/again", "bin/up/bin/tool"), link("tool/missing", "bin/nothing")))

	if name, err := held.Unpack(t.Context(), blob, store.FormatTarGz, ""); err != nil {
		t.Errorf("links that stay inside: Unpack = %s, %v", name, err)
	}
}

// An archive with two names the disk takes for one is whole only where they
// are apart: it unpacks there, and elsewhere is refused by saying so.
func TestUnpackSaysWhenTheDiskTakesTwoNamesForOne(t *testing.T) {
	t.Parallel()

	probe := t.TempDir()
	if err := os.WriteFile(filepath.Join(probe, "Name"), nil, 0o600); err != nil {
		t.Fatal(err)
	}

	_, statErr := os.Stat(filepath.Join(probe, "name"))
	folds := statErr == nil

	// One letter in its two Unicode forms: a disk may fold case and tell these apart.
	composed, decomposed := "caf\u00e9", "cafe\u0301"

	if err := os.WriteFile(filepath.Join(probe, composed), nil, 0o600); err != nil {
		t.Fatal(err)
	}

	_, statErr = os.Stat(filepath.Join(probe, decomposed))
	forms := statErr == nil

	for title, items := range map[string][]item{
		"two directories":          {{name: "Tool/a", body: "a"}, {name: "tool/b", body: "b"}},
		"two files":                {{name: "README", body: "a"}, {name: "readme", body: "b"}},
		"a file under a directory": {{name: "Tool/a", body: "a"}, {name: "tool/a", body: "b"}},
		"a link and a file":        {{name: "bin/Run", body: "a"}, {name: "bin/run", kind: tar.TypeSymlink, target: "Run"}},
		"a directory, deeper":      {{name: "a/B/c", body: "a"}, {name: "a/b/d", body: "b"}},
		"a file, then a directory": {{name: "Tool", body: "a"}, {name: "tool/y", body: "b"}},
		"a link, then a directory": {{name: "lib", kind: tar.TypeSymlink, target: "x"}, {name: "Lib/x", body: "b"}},
		"beside a hard link of the name held": {
			{name: "bin/tool", body: "a"}, {name: "bin/t", kind: tar.TypeLink, target: "bin/tool"}, {name: "bin/Tool", body: "b"},
		},
		"two forms of a letter":     {{name: composed, body: "a"}, {name: decomposed, body: "b"}},
		"the same name, as written": {{name: "Tool/a", body: "a"}, {name: "Tool/b", body: "b"}},
	} {
		for format, archive := range map[store.Format]func(*testing.T, ...item) string{
			store.FormatTarGz: targz, store.FormatZip: zipped,
		} {
			held := open(t)

			name, err := held.Unpack(t.Context(), held.put(t, archive(t, items...)), format, "")

			taken := folds
			if title == "two forms of a letter" {
				taken = forms
			}

			if !taken || title == "the same name, as written" {
				if err != nil {
					t.Errorf("%s (%s): Unpack = %v; want the tree", title, format, err)
				}

				continue
			}

			if !errors.Is(err, store.ErrUnsupported) || !strings.Contains(err.Error(), "\" for one name") {
				t.Errorf(
					"%s (%s): Unpack = %s, %v; want it refused, naming the two spellings",
					title,
					format,
					name,
					err,
				)

				continue
			}

			if title == "beside a hard link of the name held" && format == store.FormatTarGz &&
				!strings.Contains(err.Error(), `"bin/tool"`) {
				t.Errorf("%s: %v; want the name that differs by case, not its hard link", title, err)
			}

			if title == "two forms of a letter" && !strings.Contains(err.Error(), `\u0301`) {
				t.Errorf("%s (%s): %v; want the two forms told apart", title, format, err)
			}

			if left := held.leftovers(t); len(left) != 0 {
				t.Errorf("%s (%s): a refused archive left %v behind", title, format, left)
			}
		}
	}
}

// Of two prunings at once each entry is one's to remove: the other neither
// counts it, nor calls it left, nor says again that it was checked. A record
// with no entry would vouch for whatever is put at its place next, which is
// what a restored cache does.
func TestPruningsAtOnceLeaveNoRecordOfWhatIsGone(t *testing.T) {
	t.Parallel()

	later := time.Now().Add(time.Hour)

	for round := range 3 {
		held := open(t)
		paths := map[digest.Digest]string{}

		for index := range 60 {
			name := held.put(t, fmt.Sprintf("round %d, blob %d", round, index))

			path, found, err := held.Blob(name)
			if !found || err != nil {
				t.Fatalf("a blob just put: held %v, %v", found, err)
			}

			paths[name] = path
		}

		var (
			group   sync.WaitGroup
			removed [2]store.Pruned
			failed  [2]error
		)

		for index, pruning := range []rig{held, reopen(t, held.dir, held.verified)} {
			group.Go(func() {
				removed[index], failed[index] = pruning.Prune(t.Context(), nil, later, false)
			})
		}

		group.Wait()

		if err := errors.Join(failed[:]...); err != nil || removed[0].Blobs+removed[1].Blobs != len(paths) {
			t.Fatalf("two prunings at once removed %d and %d of %d blobs: %v",
				removed[0].Blobs, removed[1].Blobs, len(paths), err)
		}

		for name, path := range paths {
			if err := errors.Join(
				os.MkdirAll(filepath.Dir(path), 0o755), os.WriteFile(path, []byte("other bytes"), 0o644),
			); err != nil {
				t.Fatal(err)
			}

			if _, found, err := held.Blob(name); found || !errors.Is(err, store.ErrCorrupt) {
				t.Fatalf("other bytes at the place of a blob that was pruned: held %v, %v; want %v",
					found, err, store.ErrCorrupt)
			}
		}
	}
}

// Check looks and makes nothing: a store not made yet is not wrong, and is not
// there afterwards either; a place of it that a file is at is refused.
func TestCheckLooksAtAStoreWithoutMakingIt(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	places := store.Places{
		Trees: filepath.Join(
			dir,
			"store",
		),
		Blobs:    filepath.Join(dir, "store"),
		Verified: filepath.Join(dir, "verified"),
	}

	if err := store.Check(places); err != nil {
		t.Errorf("Check of a store not made yet = %v", err)
	}

	if left, err := os.ReadDir(dir); err != nil || len(left) != 0 {
		t.Errorf("Check left %v, %v; want nothing made", left, err)
	}

	if _, err := store.Open(places, store.Limits{}); err != nil {
		t.Fatal(err)
	}

	if err := store.Check(places); err != nil {
		t.Errorf("Check of a store that opened = %v", err)
	}

	taken := store.Places{Trees: filepath.Join(dir, "taken"), Blobs: places.Blobs, Verified: places.Verified}

	if err := errors.Join(
		os.MkdirAll(taken.Trees, 0o755),
		os.WriteFile(filepath.Join(taken.Trees, "trees"), []byte("a file"), 0o600),
	); err != nil {
		t.Fatal(err)
	}

	if err := store.Check(taken); !errors.Is(err, store.ErrPlace) {
		t.Errorf("Check, with a file where the trees are kept = %v, want %v", err, store.ErrPlace)
	}

	above := store.Places{
		Trees:    filepath.Join(taken.Trees, "trees", "under"),
		Blobs:    places.Blobs,
		Verified: places.Verified,
	}

	if err := store.Check(above); !errors.Is(err, store.ErrPlace) {
		t.Errorf("Check, with a file above where the trees are kept = %v, want %v", err, store.ErrPlace)
	}
}

// Check answers of a store what Open does with it: a directory reached by a
// symbolic link is a directory to both, and a link to nothing stops both,
// whether it is where a directory of the store is or above one.
func TestCheckFollowsALinkAsOpenDoes(t *testing.T) {
	t.Parallel()

	for title, at := range map[string]string{
		"the trees":                  filepath.Join("store", "trees"),
		"the blobs":                  filepath.Join("store", "blobs"),
		"the temporary files":        filepath.Join("store", "tmp"),
		"the store's own directory":  "store",
		"the records' own directory": "verified",
		"above the store":            "root",
	} {
		t.Run(title, func(t *testing.T) {
			t.Parallel()

			dir := t.TempDir()
			under := dir

			if at == "root" {
				under = filepath.Join(dir, "root")
			}

			places := store.Places{
				Trees: filepath.Join(under, "store"), Blobs: filepath.Join(under, "store"),
				Verified: filepath.Join(under, "verified"),
			}
			elsewhere := filepath.Join(dir, "elsewhere")
			linked := filepath.Join(dir, at)

			if err := errors.Join(os.MkdirAll(elsewhere, 0o755), os.MkdirAll(filepath.Dir(linked), 0o755)); err != nil {
				t.Fatal(err)
			}

			if err := os.Symlink(elsewhere, linked); err != nil {
				t.Skipf("no symbolic link can be made here: %v", err)
			}

			if err := store.Check(places); err != nil {
				t.Errorf("Check, with a link to a directory = %v", err)
			}

			if _, err := store.Open(places, store.Limits{}); err != nil {
				t.Errorf("Open, with a link to a directory = %v", err)
			}

			if err := os.RemoveAll(elsewhere); err != nil {
				t.Fatal(err)
			}

			if err := store.Check(places); !errors.Is(err, store.ErrPlace) {
				t.Errorf("Check, with a link to nothing = %v, want %v", err, store.ErrPlace)
			}

			if _, err := store.Open(places, store.Limits{}); err == nil {
				t.Error("Open, with a link to nothing, opened")
			}
		})
	}
}

func TestUnpackHoldsATreeAlreadyThereToItsName(t *testing.T) {
	t.Parallel()

	archive := targz(t, tool()...)

	// A store whose tree is there before this root ever unpacked it: what a
	// cache restores.
	there := func(t *testing.T) (rig, digest.Digest, string) {
		t.Helper()

		first := open(t)

		name, err := first.Unpack(t.Context(), first.put(t, archive), store.FormatTarGz, "")
		if err != nil {
			t.Fatal(err)
		}

		tree, found, err := first.Tree(name)
		if !found || err != nil {
			t.Fatalf("the tree unpacked: held %v, %v", found, err)
		}

		return first.restored(t), name, tree
	}

	t.Run("intact", func(t *testing.T) {
		t.Parallel()

		restored, name, _ := there(t)

		again, err := restored.Unpack(t.Context(), digest.Of([]byte(archive)), store.FormatTarGz, "")
		if err != nil || again != name {
			t.Fatalf("unpacking onto an intact tree: %s, %v; want %s", again, err, name)
		}

		if _, found, err := restored.Tree(name); !found || err != nil {
			t.Errorf("the tree after it: held %v, %v", found, err)
		}
	})

	t.Run("altered", func(t *testing.T) {
		t.Parallel()

		restored, name, tree := there(t)

		rewrite(t, filepath.Join(tree, "tool", "bin", "tool"), "#!/bin/sh\necho other\n", 0o555)

		if _, err := restored.Unpack(
			t.Context(), digest.Of([]byte(archive)), store.FormatTarGz, "",
		); !errors.Is(err, store.ErrCorrupt) {
			t.Errorf("unpacking onto an altered tree: %v; want ErrCorrupt", err)
		}

		// Nothing recorded the altered tree as checked: it is read again, and
		// refused again.
		if _, found, err := restored.Tree(name); found || !errors.Is(err, store.ErrCorrupt) {
			t.Errorf("the altered tree after it: held %v, %v; want ErrCorrupt", found, err)
		}

		if left := restored.leftovers(t); len(left) != 0 {
			t.Errorf("the refusal left %v in the store's temporary directory", left)
		}
	})
}

// What stands at a blob's name when the blob just received cannot take it is
// held to that name, as a tree is: here a directory, which no rename of a file
// replaces on any system.
func TestAddBlobHoldsWhatIsAtItsNameToIt(t *testing.T) {
	t.Parallel()

	const content = "the content of a blob"

	held := open(t)
	name := digest.Of([]byte(content))

	entry := filepath.Join(held.dir, "blobs", name.Algorithm(), name.Hex()[:2], name.Hex())
	if err := os.MkdirAll(entry, 0o750); err != nil {
		t.Fatal(err)
	}

	if _, _, err := held.AddBlob(t.Context(), strings.NewReader(content)); err == nil {
		t.Error("a blob added where a directory has its name: no error")
	}

	// Nothing recorded the directory as the blob: it is read again, and
	// refused again.
	if path, found, err := held.Blob(name); found || err == nil {
		t.Errorf("the blob after it: %q, held %v, %v; want an error", path, found, err)
	}

	if left := held.leftovers(t); len(left) != 0 {
		t.Errorf("the refusal left %v in the store's temporary directory", left)
	}
}
