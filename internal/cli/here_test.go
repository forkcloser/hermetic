package cli_test

import (
	"context"

	"github.com/forkcloser/hermetic/internal/cli"
	"github.com/forkcloser/hermetic/internal/tooltest"
)

// here runs the command line in this process. It writes programs a test starts
// afterwards, the launcher and the tools it unpacks, and no child is started
// meanwhile: every child of these tests is run by [tooltest.Run].
func here(ctx context.Context, app cli.App) int {
	written := tooltest.Writing()
	defer written()

	return app.Run(ctx)
}
