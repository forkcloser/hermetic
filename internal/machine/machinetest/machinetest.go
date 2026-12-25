// Package machinetest makes, for tests, files that say what they were built
// for as a program does, and hold nothing to run.
package machinetest

import (
	"bytes"
	"debug/elf"
	"debug/macho"
	"debug/pe"
	"encoding/binary"
	"slices"
	"testing"

	"github.com/forkcloser/hermetic/internal/machine"
)

// stubSize is the length of the header of MS-DOS a PE file begins with: its
// last four bytes say where the PE header is, which is right after it here.
const stubSize = 0x40

// Program is the first bytes of a program built for a system and one of its
// architectures, as Go names them, or, on macOS, for several: a universal
// program.
func Program(tb testing.TB, system string, archs ...string) []byte {
	tb.Helper()

	if len(archs) == 0 || (len(archs) > 1 && system != machine.Darwin) {
		tb.Fatalf("a program of %s for %v", system, archs)
	}

	switch system {
	case machine.Linux:
		return written(tb, binary.LittleEndian, elf.Header64{
			Ident: [elf.EI_NIDENT]byte{
				0x7f, 'E', 'L', 'F', byte(elf.ELFCLASS64), byte(elf.ELFDATA2LSB), byte(elf.EV_CURRENT),
			},
			Type: uint16(elf.ET_EXEC),
			Machine: uint16(
				numbered(
					tb,
					map[string]elf.Machine{machine.AMD64: elf.EM_X86_64, machine.ARM64: elf.EM_AARCH64},
					archs[0],
				),
			),
		})
	case machine.Windows:
		// The header of MS-DOS, whose last four bytes say where the PE one is.
		stub := make([]byte, stubSize)
		stub[0], stub[1] = 'M', 'Z'
		binary.LittleEndian.PutUint32(stub[stubSize-4:], stubSize)

		return slices.Concat(stub, []byte{'P', 'E', 0, 0}, written(tb, binary.LittleEndian, pe.FileHeader{
			Machine: numbered(tb, map[string]uint16{
				machine.AMD64: pe.IMAGE_FILE_MACHINE_AMD64, machine.ARM64: pe.IMAGE_FILE_MACHINE_ARM64,
			}, archs[0]),
		}))
	case machine.Darwin:
		cpus := map[string]macho.Cpu{machine.AMD64: macho.CpuAmd64, machine.ARM64: macho.CpuArm64}

		if len(archs) == 1 {
			return written(
				tb,
				binary.LittleEndian,
				macho.FileHeader{Magic: macho.Magic64, Cpu: numbered(tb, cpus, archs[0])},
			)
		}

		// #nosec G115 -- the architectures a test names: a handful.
		file := written(tb, binary.BigEndian, macho.MagicFat, uint32(len(archs)))
		for _, arch := range archs {
			file = append(file, written(tb, binary.BigEndian, macho.FatArchHeader{Cpu: numbered(tb, cpus, arch)})...)
		}

		return file
	}

	tb.Fatalf("no program of %s", system)

	return nil
}

func numbered[N any](tb testing.TB, numbers map[string]N, arch string) N {
	tb.Helper()

	number, known := numbers[arch]
	if !known {
		tb.Fatalf("no number for %s", arch)
	}

	return number
}

func written(tb testing.TB, order binary.ByteOrder, values ...any) []byte {
	tb.Helper()

	var file bytes.Buffer

	for _, value := range values {
		if err := binary.Write(&file, order, value); err != nil {
			tb.Fatal(err)
		}
	}

	return file.Bytes()
}
