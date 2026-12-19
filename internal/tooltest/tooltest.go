// Package tooltest makes the programs tests publish as tools. A test writes one
// as a shell script; where no shell runs it, the program is one that does what
// the script says, which sets what a script may say: lines of echo and exit,
// with variables as $NAME and ${NAME:-default}. A compiled program reads one
// line more, which no shell does: await says its line, then waits for the
// console's interrupt.
package tooltest

import (
	"encoding/binary"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"sync"
	"testing"
)

// Magic ends a program [Compiled] made, after its script and the script's
// length in eight bytes, the most significant first.
const Magic = "tooltest"

const windows = "windows"

// Exe is what the name of a program's file ends with on this system.
func Exe() string {
	if runtime.GOOS == windows {
		return ".exe"
	}

	return ""
}

// Program is the bytes of a file this system runs, that does what script, a
// shell script, says: the script itself, and on Windows [Compiled].
func Program(tb testing.TB, script string) []byte {
	tb.Helper()

	if runtime.GOOS != windows {
		return []byte(script)
	}

	return Compiled(tb, script)
}

// Compiled is a program built for this system that does what script says,
// whatever the system. Two scripts give two files, as two scripts are.
func Compiled(tb testing.TB, script string) []byte {
	tb.Helper()

	interpreter, err := built()
	if err != nil {
		tb.Fatal(err)
	}

	length := make([]byte, binary.Size(uint64(0)))
	binary.BigEndian.PutUint64(length, uint64(len(script)))

	return slices.Concat(interpreter, []byte(script), length, []byte(Magic))
}

// built is the interpreter, compiled once for the tests of a process.
//
//nolint:gochecknoglobals // set once, at its first use.
var built = sync.OnceValues(func() ([]byte, error) {
	dir, err := os.MkdirTemp("", "tooltest-")
	if err != nil {
		return nil, fmt.Errorf("build the interpreter: %w", err)
	}

	defer os.RemoveAll(dir) //nolint:errcheck // a test's scratch: nothing to lose.

	program := filepath.Join(dir, "script"+Exe())

	// #nosec G204 -- the Go command, building a package of this module.
	build := exec.Command("go", "build", "-o", program, "github.com/forkcloser/hermetic/internal/tooltest/script")

	output, err := build.CombinedOutput()
	if err != nil {
		return nil, fmt.Errorf("build the interpreter: %w: %s", err, output)
	}

	interpreter, err := os.ReadFile(program) // #nosec G304 -- the file just built.
	if err != nil {
		return nil, fmt.Errorf("build the interpreter: %w", err)
	}

	return interpreter, nil
})
