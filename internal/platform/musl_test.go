package platform_test

import (
	"bytes"
	"debug/elf"
	"encoding/binary"
	"os"
	"path/filepath"
	"testing"

	"github.com/forkcloser/hermetic/internal/platform"
)

const (
	muslLoader  = "lib/ld-musl-x86_64.so.1"
	glibcLoader = "lib64/ld-linux-x86-64.so.2"
)

// program is an ELF program that asks for a dynamic loader, or for none when
// the loader is empty, as a linker writes one: a header, the program headers
// after it, and the loader's path where its program header says.
func program(t *testing.T, loader string) []byte {
	t.Helper()

	const header, segment = 64, 56

	asked := elf.Prog64{Type: uint32(elf.PT_LOAD)}
	if loader != "" {
		asked = elf.Prog64{Type: uint32(elf.PT_INTERP), Off: header + segment, Filesz: uint64(len(loader) + 1)}
	}

	var written bytes.Buffer

	for _, part := range []any{
		elf.Header64{
			Ident: [elf.EI_NIDENT]byte{
				0x7f, 'E', 'L', 'F', byte(elf.ELFCLASS64), byte(elf.ELFDATA2LSB), byte(elf.EV_CURRENT),
			},
			Type: uint16(elf.ET_DYN), Machine: uint16(elf.EM_X86_64), Version: uint32(elf.EV_CURRENT),
			Phoff: header, Ehsize: header, Phentsize: segment, Phnum: 1,
		},
		asked,
		append([]byte(loader), 0),
	} {
		if err := binary.Write(&written, binary.LittleEndian, part); err != nil {
			t.Fatal(err)
		}
	}

	return written.Bytes()
}

// put writes a file of a tree, with the directories above it.
func put(t *testing.T, root, name string, content []byte) {
	t.Helper()

	file := filepath.Join(root, filepath.FromSlash(name))

	if err := os.MkdirAll(filepath.Dir(file), 0o750); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(file, content, 0o600); err != nil {
		t.Fatal(err)
	}
}

// The C library of a system is the one its shell is linked against, whatever
// loaders are installed beside it: a system of glibc that builds for musl has
// both. Only a shell that names no loader leaves what is installed to say, and
// then musl's loader alone is a system of musl.
func TestMusl(t *testing.T) {
	t.Parallel()

	// What is at bin/sh, each a function that puts it in a tree.
	linked := func(loader string) func(*testing.T, string) {
		return func(t *testing.T, root string) {
			t.Helper()
			put(t, root, "bin/sh", program(t, "/"+loader))
		}
	}

	behind := func(loader string) func(*testing.T, string) {
		return func(t *testing.T, root string) {
			t.Helper()
			put(t, root, "bin/dash", program(t, "/"+loader))

			if err := os.Symlink("dash", filepath.Join(root, "bin", "sh")); err != nil {
				t.Skipf("no symbolic link can be made here: %v", err)
			}
		}
	}

	silent := map[string]func(*testing.T, string){
		"a static shell": func(t *testing.T, root string) {
			t.Helper()
			put(t, root, "bin/sh", program(t, ""))
		},
		"a script for a shell": func(t *testing.T, root string) {
			t.Helper()
			put(t, root, "bin/sh", []byte("#!/bin/busybox sh\n"))
		},
		"a shell that is not read": func(t *testing.T, root string) {
			t.Helper()

			if err := os.MkdirAll(filepath.Join(root, "bin", "sh"), 0o750); err != nil {
				t.Fatal(err)
			}
		},
		"no shell": func(*testing.T, string) {},
	}

	type system struct {
		shell     func(*testing.T, string)
		installed []string
		musl      bool
	}

	both := []string{muslLoader, glibcLoader}

	systems := map[string]system{
		"glibc's shell, both loaders installed":               {linked(glibcLoader), both, false},
		"glibc's shell behind a link, both loaders installed": {behind(glibcLoader), both, false},
		"glibc's shell, musl's loader alone installed":        {linked(glibcLoader), []string{muslLoader}, false},
		"musl's shell, its loader installed":                  {linked(muslLoader), []string{muslLoader}, true},
		"musl's shell, both loaders installed":                {linked(muslLoader), both, true},
		"musl's shell, no loader installed":                   {linked(muslLoader), nil, true},
		"musl's shell behind a link, both loaders installed":  {behind(muslLoader), both, true},
	}

	for title, shell := range silent {
		systems[title+", musl's loader installed"] = system{shell, []string{muslLoader}, true}
		systems[title+", both loaders installed"] = system{shell, both, false}
		systems[title+", no loader installed"] = system{shell, nil, false}
		systems[title+", glibc's loader installed"] = system{shell, []string{glibcLoader}, false}
	}

	for title, test := range systems {
		t.Run(title, func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()

			for _, loader := range test.installed {
				put(t, root, loader, nil)
			}

			test.shell(t, root)

			if musl, err := platform.Musl(root); err != nil || musl != test.musl {
				t.Errorf("Musl = %v, %v; want %v", musl, err, test.musl)
			}
		})
	}
}
