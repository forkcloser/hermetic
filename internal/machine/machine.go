// Package machine reads what a program was built for from its first bytes: the
// operating system whose format it is in, and the architectures it holds code
// for.
//
// It reads the few fields that say so, each at its fixed place, and nothing
// else of the file: no section, no symbol, no table whose size the file sets
// but the architectures of a universal program, which are counted and bounded.
package machine

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
)

// Systems and architectures, as Go names them.
const (
	Linux   = "linux"
	Darwin  = "darwin"
	Windows = "windows"

	AMD64 = "amd64"
	ARM64 = "arm64"
	I386  = "386"
	ARM   = "arm"
)

// Built is what a program was built for.
type Built struct {
	// OS is the operating system the program's format is the one of: ELF is
	// Linux's among the systems hermetic knows, Mach-O is macOS's, PE is
	// Windows's.
	OS string
	// Archs is the architectures the program holds code for, as Go names them
	// where it has a name for one, and as the format numbers them otherwise.
	// A universal program of macOS holds several.
	Archs []string
}

// For reports whether the program runs, as it is, on a system and an
// architecture.
func (b Built) For(system, arch string) bool {
	return b.OS == system && slices.Contains(b.Archs, arch)
}

// String is the program's build as an error says it: "linux/amd64",
// "darwin/amd64+arm64".
func (b Built) String() string {
	return b.OS + "/" + strings.Join(b.Archs, "+")
}

// What a Mach-O file begins with, read most significant byte first: a program
// for one architecture, of 32 or 64 bits, in either byte order, and a
// universal one, whose records are of 20 or 32 bytes.
const (
	machO32         = 0xfeedface
	machO64         = 0xfeedfacf
	machO32Swapped  = 0xcefaedfe
	machO64Swapped  = 0xcffaedfe
	universal32     = 0xcafebabe
	universal64     = 0xcafebabf
	universalRecord = 20
	universalLong   = 32
)

// universalMost is how many architectures a universal program is read for. A
// compiled class of Java begins with the same four bytes, and the number that
// follows them is its version, 45 at least: more than this is no program.
const universalMost = 16

// peWhere is where a file of MS-DOS says its PE header is.
const peWhere = 0x3c

// Read reads what a program was built for. A file in none of the three formats
// (a script, a text, anything else) is no program, and no error: it says
// nothing of where it runs.
func Read(file io.ReaderAt) (Built, bool, error) {
	var magic [4]byte

	if short, err := at(file, magic[:], 0); err != nil || short {
		return Built{}, false, err
	}

	switch {
	case magic == [4]byte{0x7f, 'E', 'L', 'F'}:
		return elf(file)
	case magic[0] == 'M' && magic[1] == 'Z':
		return pe(file)
	}

	switch binary.BigEndian.Uint32(magic[:]) {
	case machO32, machO64:
		return thin(file, binary.BigEndian)
	case machO32Swapped, machO64Swapped:
		return thin(file, binary.LittleEndian)
	case universal32:
		return universal(file, universalRecord)
	case universal64:
		return universal(file, universalLong)
	}

	return Built{}, false, nil
}

// at fills into from the bytes of a file at an offset, and reports whether the
// file ends before they do.
func at(file io.ReaderAt, into []byte, offset int64) (short bool, err error) {
	_, err = file.ReadAt(into, offset)

	switch {
	case errors.Is(err, io.EOF), errors.Is(err, io.ErrUnexpectedEOF):
		return true, nil
	case err != nil:
		return false, fmt.Errorf("read a program's first bytes: %w", err)
	}

	return false, nil
}

// elf reads the machine of an ELF file: two bytes at 18, in the order the
// sixth byte says.
func elf(file io.ReaderAt) (Built, bool, error) {
	var header [20]byte

	if short, err := at(file, header[:], 0); err != nil || short {
		return Built{}, false, err
	}

	var order binary.ByteOrder

	switch header[5] {
	case 1:
		order = binary.LittleEndian
	case 2:
		order = binary.BigEndian
	default:
		return Built{}, false, nil
	}

	number := order.Uint16(header[18:])

	arch, named := map[uint16]string{3: I386, 40: ARM, 62: AMD64, 183: ARM64}[number]
	if !named {
		arch = fmt.Sprintf("ELF machine %d", number)
	}

	return Built{OS: Linux, Archs: []string{arch}}, true, nil
}

// pe reads the machine of a PE file: two bytes after the four of "PE\0\0",
// which are where the four bytes at [peWhere] say.
func pe(file io.ReaderAt) (Built, bool, error) {
	var where [4]byte

	if short, err := at(file, where[:], peWhere); err != nil || short {
		return Built{}, false, err
	}

	var header [6]byte

	short, err := at(file, header[:], int64(binary.LittleEndian.Uint32(where[:])))
	if err != nil || short || [4]byte(header[:4]) != [4]byte{'P', 'E', 0, 0} {
		return Built{}, false, err
	}

	number := binary.LittleEndian.Uint16(header[4:])

	arch, named := map[uint16]string{0x14c: I386, 0x1c0: ARM, 0x1c4: ARM, 0x8664: AMD64, 0xaa64: ARM64}[number]
	if !named {
		arch = fmt.Sprintf("PE machine 0x%04x", number)
	}

	return Built{OS: Windows, Archs: []string{arch}}, true, nil
}

// cpu names the processor a Mach-O file numbers.
func cpu(number uint32) string {
	arch, named := map[uint32]string{7: I386, 12: ARM, 0x01000007: AMD64, 0x0100000c: ARM64}[number]
	if !named {
		return fmt.Sprintf("Mach-O cpu 0x%08x", number)
	}

	return arch
}

// thin reads the processor of a Mach-O file for one architecture: four bytes
// after the four that say its byte order.
func thin(file io.ReaderAt, order binary.ByteOrder) (Built, bool, error) {
	var header [8]byte

	if short, err := at(file, header[:], 0); err != nil || short {
		return Built{}, false, err
	}

	return Built{OS: Darwin, Archs: []string{cpu(order.Uint32(header[4:]))}}, true, nil
}

// universal reads the processors of a universal Mach-O file: a count, then as
// many records of size bytes, each beginning with its processor.
func universal(file io.ReaderAt, size int64) (Built, bool, error) {
	var header [8]byte

	if short, err := at(file, header[:], 0); err != nil || short {
		return Built{}, false, err
	}

	count := binary.BigEndian.Uint32(header[4:])
	if count == 0 || count > universalMost {
		return Built{}, false, nil
	}

	built := Built{OS: Darwin}

	for index := range int64(count) {
		var record [4]byte

		if short, err := at(file, record[:], int64(len(header))+index*size); err != nil || short {
			return Built{}, false, err
		}

		if arch := cpu(binary.BigEndian.Uint32(record[:])); !slices.Contains(built.Archs, arch) {
			built.Archs = append(built.Archs, arch)
		}
	}

	return built, true, nil
}
