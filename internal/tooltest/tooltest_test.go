package tooltest_test

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/forkcloser/hermetic/internal/tooltest"
)

const script = `#!/bin/sh
echo "MODE=$MODE TOKEN=${TOKEN:-unset} EMPTY=${EMPTY:-none}"
echo greet v1.0.0
exit "${STATUS:-0}"
`

func TestACompiledProgramDoesWhatItsScriptSays(t *testing.T) {
	t.Parallel()

	program := filepath.Join(t.TempDir(), "greet"+tooltest.Exe())
	if err := os.WriteFile(program, tooltest.Compiled(t, script), 0o700); err != nil {
		t.Fatal(err)
	}

	command := exec.CommandContext(t.Context(), program)
	command.Env = []string{"MODE=plain", "EMPTY=", "STATUS=7"}

	said, err := command.Output()

	exit, exited := errors.AsType[*exec.ExitError](err)
	if !exited || exit.ExitCode() != 7 {
		t.Fatalf("the program exited %v, want 7", err)
	}

	if want := "MODE=plain TOKEN=unset EMPTY=none\ngreet v1.0.0\n"; string(said) != want {
		t.Errorf("the program said %q, want %q", said, want)
	}

	if other := tooltest.Compiled(t, "#!/bin/sh\n"); bytes.Equal(other, tooltest.Compiled(t, script)) {
		t.Error("two scripts made one file")
	}
}
