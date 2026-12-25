package machine_test

import (
	"bytes"
	"debug/elf"
	"debug/macho"
	"debug/pe"
	"encoding/binary"
	"os"
	"runtime"
	"slices"
	"testing"

	"github.com/forkcloser/hermetic/internal/machine"
)

// header is a value of one of the formats' own headers, as Go's readers of
// them lay it out, in the bytes of a file.
func header(t *testing.T, order binary.ByteOrder, values ...any) []byte {
	t.Helper()

	var written bytes.Buffer

	for _, value := range values {
		if err := binary.Write(&written, order, value); err != nil {
			t.Fatal(err)
		}
	}

	return written.Bytes()
}

func elfFile(t *testing.T, order binary.ByteOrder, data elf.Data, number elf.Machine) []byte {
	t.Helper()

	return header(t, order, elf.Header64{
		Ident:   [elf.EI_NIDENT]byte{0x7f, 'E', 'L', 'F', byte(elf.ELFCLASS64), byte(data), byte(elf.EV_CURRENT)},
		Type:    uint16(elf.ET_EXEC),
		Machine: uint16(number),
	})
}

func peFile(t *testing.T, number uint16) []byte {
	t.Helper()

	// The header of MS-DOS, whose last four bytes say where the PE one is.
	stub := make([]byte, 0x40, 0x80)
	stub[0], stub[1] = 'M', 'Z'
	binary.LittleEndian.PutUint32(stub[0x3c:], 0x80)

	return slices.Concat(stub[:0x80], []byte{'P', 'E', 0, 0},
		header(t, binary.LittleEndian, pe.FileHeader{Machine: number}))
}

func universalFile(t *testing.T, cpus ...macho.Cpu) []byte {
	t.Helper()

	file := header(t, binary.BigEndian, macho.MagicFat, uint32(len(cpus)))

	for _, cpu := range cpus {
		file = append(file, header(t, binary.BigEndian, macho.FatArchHeader{Cpu: cpu})...)
	}

	return file
}

func TestRead(t *testing.T) {
	t.Parallel()

	for name, test := range map[string]struct {
		file []byte
		want machine.Built
	}{
		"ELF, x86-64": {
			elfFile(t, binary.LittleEndian, elf.ELFDATA2LSB, elf.EM_X86_64),
			machine.Built{OS: "linux", Archs: []string{"amd64"}},
		},
		"ELF, arm64": {
			elfFile(t, binary.LittleEndian, elf.ELFDATA2LSB, elf.EM_AARCH64),
			machine.Built{OS: "linux", Archs: []string{"arm64"}},
		},
		"ELF, 32 bits": {
			elfFile(t, binary.LittleEndian, elf.ELFDATA2LSB, elf.EM_386),
			machine.Built{OS: "linux", Archs: []string{"386"}},
		},
		"ELF, a machine Go does not name as hermetic's, most significant byte first": {
			elfFile(t, binary.BigEndian, elf.ELFDATA2MSB, elf.EM_S390),
			machine.Built{OS: "linux", Archs: []string{"ELF machine 22"}},
		},
		"Mach-O, arm64": {
			header(t, binary.LittleEndian, macho.FileHeader{Magic: macho.Magic64, Cpu: macho.CpuArm64}),
			machine.Built{OS: "darwin", Archs: []string{"arm64"}},
		},
		"Mach-O, x86-64": {
			header(t, binary.LittleEndian, macho.FileHeader{Magic: macho.Magic64, Cpu: macho.CpuAmd64}),
			machine.Built{OS: "darwin", Archs: []string{"amd64"}},
		},
		"Mach-O, PowerPC, most significant byte first": {
			header(t, binary.BigEndian, macho.FileHeader{Magic: macho.Magic32, Cpu: macho.CpuPpc}),
			machine.Built{OS: "darwin", Archs: []string{"Mach-O cpu 0x00000012"}},
		},
		"Mach-O, universal": {
			universalFile(t, macho.CpuAmd64, macho.CpuArm64),
			machine.Built{OS: "darwin", Archs: []string{"amd64", "arm64"}},
		},
		"PE, x86-64": {
			peFile(t, pe.IMAGE_FILE_MACHINE_AMD64),
			machine.Built{OS: "windows", Archs: []string{"amd64"}},
		},
		"PE, arm64": {
			peFile(t, pe.IMAGE_FILE_MACHINE_ARM64),
			machine.Built{OS: "windows", Archs: []string{"arm64"}},
		},
		"PE, 32 bits": {
			peFile(t, pe.IMAGE_FILE_MACHINE_I386),
			machine.Built{OS: "windows", Archs: []string{"386"}},
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			got, native, err := machine.Read(bytes.NewReader(test.file))
			if err != nil || !native || got.OS != test.want.OS || !slices.Equal(got.Archs, test.want.Archs) {
				t.Errorf("Read = %+v, %t, %v; want %+v", got, native, err, test.want)
			}
		})
	}
}

// What is no program of a system says nothing, and is no error: a script, a
// file too short to say, a file that only begins as a program does.
func TestReadTakesWhatIsNoProgramForNone(t *testing.T) {
	t.Parallel()

	class := header(t, binary.BigEndian, macho.MagicFat, uint16(0), uint16(52))

	for name, file := range map[string][]byte{
		"nothing":                              nil,
		"a script":                             []byte("#!/bin/sh\necho greet\n"),
		"three bytes":                          {0x7f, 'E', 'L'},
		"an ELF cut before its machine":        elfFile(t, binary.LittleEndian, elf.ELFDATA2LSB, elf.EM_X86_64)[:18],
		"an ELF that says no byte order":       elfFile(t, binary.LittleEndian, elf.ELFDATANONE, elf.EM_X86_64),
		"a program of MS-DOS":                  peFile(t, pe.IMAGE_FILE_MACHINE_AMD64)[:0x40],
		"MZ, and no PE where it says":          append(peFile(t, 0)[:0x80], "NE\x00\x00\x00\x00"...),
		"a class of Java":                      class,
		"a universal program of none":          universalFile(t),
		"a universal program cut in its count": universalFile(t, macho.CpuAmd64, macho.CpuArm64)[:20],
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			if got, native, err := machine.Read(bytes.NewReader(file)); err != nil || native {
				t.Errorf("Read = %+v, %t, %v; want no program and no error", got, native, err)
			}
		})
	}
}

// The test's own program is one this system built, for this machine.
func TestReadKnowsAProgramOfThisSystem(t *testing.T) {
	t.Parallel()

	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}

	file, err := os.Open(self)
	if err != nil {
		t.Fatal(err)
	}

	defer file.Close() //nolint:errcheck // read only.

	got, native, err := machine.Read(file)
	if err != nil || !native || !got.For(runtime.GOOS, runtime.GOARCH) {
		t.Errorf("Read of %s = %+v, %t, %v; want a program for %s/%s",
			self, got, native, err, runtime.GOOS, runtime.GOARCH)
	}

	if got.For(runtime.GOOS, "an architecture") || got.For("a system", runtime.GOARCH) {
		t.Errorf("%+v is for a system or an architecture nobody named", got)
	}
}
