// Command script does what the shell script appended to its own file says, for
// tests on a system with no shell: see the package tooltest.
package main

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"regexp"
	"strconv"
	"strings"

	"github.com/forkcloser/hermetic/internal/tooltest"
)

// unreadable is the status of a program that cannot do what its script says,
// which no script of a test exits with.
const unreadable = 97

func main() {
	script, err := appended()
	if err != nil {
		fmt.Fprintln(os.Stderr, "tooltest:", err)
		os.Exit(unreadable)
	}

	for line := range strings.Lines(script) {
		command, rest, _ := strings.Cut(strings.TrimSpace(line), " ")
		said := expand(strings.ReplaceAll(rest, `"`, ""))

		switch {
		case command == "" || strings.HasPrefix(command, "#"):
		case command == "echo":
			fmt.Fprintln(os.Stdout, said)
		case command == "await":
			// Not a shell's: it waits for the console's interrupt.
			interrupted := make(chan os.Signal, 1)
			signal.Notify(interrupted, os.Interrupt)
			fmt.Fprintln(os.Stdout, said)
			<-interrupted
		case command == "[":
			// Of a shell's tests, this one line: [ -n "$NAME" ] || NAME=value
			// command, which runs the command where NAME is not set.
			test, otherwise, written := strings.Cut(said, "] || ")
			if !written {
				fmt.Fprintln(os.Stderr, "tooltest: a script tests only [ -n ... ] || command, not [", said)
				os.Exit(unreadable)
			}

			// -n alone: what it tests is empty.
			if len(strings.Fields(test)) < 2 {
				child(strings.Fields(otherwise))
			}
		case command == "exit":
			status, err := strconv.Atoi(said)
			if err != nil {
				fmt.Fprintln(os.Stderr, "tooltest: exit", said)
				os.Exit(unreadable)
			}

			os.Exit(status)
		default:
			fmt.Fprintln(os.Stderr, "tooltest: a script says only echo, await, exit and one test, not", command)
			os.Exit(unreadable)
		}
	}
}

// child runs a command of a script, after the variables the line sets for it,
// and waits for it. As a shell does, the script goes on whatever its status.
func child(words []string) {
	environ := os.Environ()

	for len(words) > 0 && strings.Contains(words[0], "=") {
		environ, words = append(environ, words[0]), words[1:]
	}

	if len(words) == 0 {
		return
	}

	// #nosec G204 -- a test's script, which says what it runs.
	command := exec.CommandContext(context.Background(), words[0], words[1:]...)
	command.Env = environ
	command.Stdin, command.Stdout, command.Stderr = os.Stdin, os.Stdout, os.Stderr

	if err := command.Run(); err != nil {
		if _, exited := errors.AsType[*exec.ExitError](err); !exited {
			fmt.Fprintln(os.Stderr, "tooltest:", err)
		}
	}
}

// errNoScript is a file that is no program of [tooltest.Compiled].
var errNoScript = errors.New("ends with no script")

// appended reads the script at the end of this program's own file.
func appended() (string, error) {
	path, err := os.Executable()
	if err != nil {
		return "", fmt.Errorf("find this program: %w", err)
	}

	read, err := os.ReadFile(path) // #nosec G304 -- this program's own file.
	if err != nil {
		return "", fmt.Errorf("read this program: %w", err)
	}

	content, marked := strings.CutSuffix(string(read), tooltest.Magic)

	size := binary.Size(uint64(0))
	if !marked || len(content) < size {
		return "", fmt.Errorf("%s %w", path, errNoScript)
	}

	length := binary.BigEndian.Uint64([]byte(content[len(content)-size:]))
	content = content[:len(content)-size]

	if length > uint64(len(content)) {
		return "", fmt.Errorf("%s %w: it says one longer than itself", path, errNoScript)
	}

	return content[uint64(len(content))-length:], nil
}

// variable is $NAME, or ${NAME:-default}.
var variable = regexp.MustCompile(`\$\{(\w+)(?::-([^}]*))?\}|\$(\w+)`)

// expand writes the variables of a line as a shell does: one that is unset or
// empty is its default, or nothing. Not a shell's: $0 is what this program was
// started as, where a script's is its file.
func expand(line string) string {
	return variable.ReplaceAllStringFunc(line, func(written string) string {
		named := variable.FindStringSubmatch(written)

		if named[3] == "0" {
			return os.Args[0]
		}

		if value := os.Getenv(named[1] + named[3]); value != "" {
			return value
		}

		return named[2]
	})
}
