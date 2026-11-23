// Command hermetic provides a project's tools, pinned by digest, and runs its
// commands with them and nothing else.
package main

import (
	"os"

	"github.com/forkcloser/hermetic/internal/cli"
)

func main() {
	os.Exit(cli.Main())
}
