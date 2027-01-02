package store_test

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"errors"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/forkcloser/hermetic/internal/store"
	"github.com/forkcloser/hermetic/internal/store/storetest"
)

// An archive is content from elsewhere. Whatever it holds, unpacking it writes
// nothing outside the store, and ends as a refusal of the archive or as a tree
// that is all inside itself: files, directories, and links that lead nowhere
// else.
//
// The archive is fuzzed as the bytes of a tar, which is compressed here, and
// as the bytes of a zip: a fuzzer does not get past a compressor's checksum.
func FuzzUnpackWritesNothingOutsideItsTree(f *testing.F) {
	for _, items := range [][]item{
		tool(),
		{{name: "tool/bin/tool", mode: 0o755, body: "run"}, {name: "tool/bin/sh", kind: tar.TypeSymlink, target: "tool"}},
		{{name: "tool", body: "run"}, {name: "other", kind: tar.TypeLink, target: "tool"}},
		{{name: "../outside/canary", body: "written"}},
		{{name: "/etc/passwd"}},
		{{name: "out", kind: tar.TypeSymlink, target: "../../outside"}, {name: "out/canary", body: "written"}},
		{{name: "a/b", kind: tar.TypeSymlink, target: "../.."}, {name: "a/b/outside/canary", body: "written"}},
		{{name: "bin/", kind: tar.TypeDir, mode: 0o4755}, {name: "bin/tool", mode: 0o6755, body: "run"}},
		{{name: "null", kind: tar.TypeChar}},
		{{name: "Tool", body: "one"}, {name: "tool", body: "other"}},
	} {
		f.Add(plainTar(items), uint8(0))
	}

	// Cut inside the content of its first file.
	f.Add(plainTar(tool())[:1030], uint8(0))
	f.Add([]byte(zippedPlain()), uint8(1))
	f.Add([]byte("#!/bin/sh\n"), uint8(2))

	f.Fuzz(func(t *testing.T, content []byte, kind uint8) {
		format, blob := store.FormatTarGz, content

		switch kind % 3 {
		case 0:
			var compressed bytes.Buffer

			writer := gzip.NewWriter(&compressed)
			if _, err := writer.Write(content); err != nil {
				t.Fatal(err)
			}

			if err := writer.Close(); err != nil {
				t.Fatal(err)
			}

			blob = compressed.Bytes()
		case 1:
			format = store.FormatZip
		case 2:
			format = store.FormatNone
		}

		base := t.TempDir()
		storetest.Writable(t, base)

		canary := filepath.Join(base, "outside", "canary")
		if err := errors.Join(
			os.Mkdir(filepath.Join(base, "outside"), 0o755), os.WriteFile(canary, []byte("untouched"), 0o600),
		); err != nil {
			t.Fatal(err)
		}

		dir, err := unpackedIn(t, filepath.Join(base, "home"), blob, format)

		if got := names(t, base); !slices.Equal(got, []string{"home", "outside"}) {
			t.Fatalf("beside the store there is %v", got)
		}

		if got := names(t, filepath.Dir(canary)); !slices.Equal(got, []string{"canary"}) {
			t.Fatalf("outside the store there is %v", got)
		}

		if read, failed := os.ReadFile(canary); failed != nil || string(read) != "untouched" {
			t.Fatalf("a file outside the store now holds %q: %v", read, failed)
		}

		if err != nil {
			if !errors.Is(err, store.ErrUnsupported) && !errors.Is(err, store.ErrUnsafe) &&
				!errors.Is(err, store.ErrTooLarge) {
				t.Fatalf("an archive is refused, and not as one that cannot be a tree: %v", err)
			}

			return
		}

		inside(t, dir)
	})
}

// unpackedIn unpacks a blob in a store of its own under home, within limits a
// fuzzed archive reaches, and returns the tree's directory.
func unpackedIn(t *testing.T, home string, blob []byte, format store.Format) (string, error) {
	t.Helper()

	storetest.Writable(t, filepath.Dir(home))

	places := store.Places{Trees: filepath.Join(home, "store"), Blobs: filepath.Join(home, "downloads")}

	held, err := store.Open(places, store.Limits{TreeBytes: 1 << 20, TreeEntries: 256})
	if err != nil {
		t.Fatal(err)
	}

	name, _, err := held.AddBlob(t.Context(), bytes.NewReader(blob))
	if err != nil {
		t.Fatal(err)
	}

	tree, err := held.Unpack(t.Context(), name, format, "tool")
	if err != nil {
		return "", err
	}

	dir, kept, err := held.Tree(tree)
	if err != nil || !kept {
		t.Fatalf("the store unpacked %s and does not hold it: %v", tree, err)
	}

	executables, err := held.Executables(tree)
	if err != nil {
		t.Fatalf("the executables of %s: %v", tree, err)
	}

	for _, each := range executables {
		file, err := held.Executable(tree, each)
		if err != nil || !strings.HasPrefix(file, dir+string(filepath.Separator)) {
			t.Fatalf("the executable %q of %s is %q: %v", each, tree, file, err)
		}
	}

	return dir, nil
}

// inside fails unless everything under a tree's directory is a file, a
// directory or a link, no file gives its owner's rights to whoever runs it, and
// every link leads to somewhere under the directory.
func inside(t *testing.T, dir string) {
	t.Helper()

	err := filepath.WalkDir(dir, func(at string, item fs.DirEntry, err error) error {
		if err != nil {
			return err
		}

		info, err := item.Info()
		if err != nil {
			return err
		}

		mode := info.Mode()

		switch {
		case mode&(fs.ModeSetuid|fs.ModeSetgid|fs.ModeSticky) != 0:
			t.Errorf("%s is %s", at, mode)
		case mode.IsRegular(), mode.IsDir():
		case mode&fs.ModeSymlink != 0:
			target, err := os.Readlink(at)
			if err != nil {
				return err
			}

			from, err := filepath.Rel(dir, filepath.Dir(at))
			if err != nil {
				return err
			}

			led := path.Join(filepath.ToSlash(from), filepath.ToSlash(target))
			if filepath.IsAbs(target) || path.IsAbs(filepath.ToSlash(target)) || led == ".." ||
				strings.HasPrefix(led, "../") {
				t.Errorf("the link %s leads to %q, out of its tree", at, target)
			}
		default:
			t.Errorf("%s is %s: neither a file, a directory nor a link", at, mode)
		}

		return nil
	})
	if err != nil {
		t.Fatalf("walk the tree %s: %v", dir, err)
	}
}

func names(t *testing.T, dir string) []string {
	t.Helper()

	held, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}

	found := make([]string, 0, len(held))
	for _, each := range held {
		found = append(found, each.Name())
	}

	return found
}

// plainTar is the items as a tar archive that nothing compresses.
func plainTar(items []item) []byte {
	var archive bytes.Buffer

	writer := tar.NewWriter(&archive)

	for _, each := range items {
		header := &tar.Header{
			Name: each.name, Typeflag: each.kind, Mode: each.mode, Linkname: each.target, Size: int64(len(each.body)),
		}

		if header.Typeflag == 0 {
			header.Typeflag = tar.TypeReg
		}

		if header.Mode == 0 {
			header.Mode = 0o644
		}

		if writer.WriteHeader(header) != nil {
			panic("a seed that is no archive: " + each.name)
		}

		if _, err := writer.Write([]byte(each.body)); err != nil {
			panic("a seed that is no archive: " + each.name)
		}
	}

	if writer.Close() != nil {
		panic("a seed that is no archive")
	}

	return archive.Bytes()
}

// zippedPlain is a tool as a zip archive.
func zippedPlain() string {
	var archive bytes.Buffer

	writer := zip.NewWriter(&archive)

	for name, body := range map[string]string{"tool/bin/tool.exe": "MZ", "tool/README": "read me\n"} {
		entry, err := writer.Create(name)
		if err != nil {
			panic("a seed that is no archive: " + name)
		}

		if _, err := entry.Write([]byte(body)); err != nil {
			panic("a seed that is no archive: " + name)
		}
	}

	if writer.Close() != nil {
		panic("a seed that is no archive")
	}

	return archive.String()
}
