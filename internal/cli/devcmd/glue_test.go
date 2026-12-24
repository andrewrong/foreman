package devcmd_test

import (
	"io"

	"github.com/andrewrong/foreman/internal/cli/devcmd"
)

// run is the dispatch of cmd/foreman for the commands of this package, so the
// tests call the command the way the binary would.
func run(args []string, stdout, stderr io.Writer) int {
	rest := args[1:]
	switch args[0] {
	case "draft":
		return devcmd.Draft(rest, stdout, stderr)
	case "l0":
		return devcmd.L0(rest, stdout, stderr)
	case "result":
		return devcmd.Result(rest, stdout, stderr)
	case "privguard":
		return devcmd.Privguard(rest, stdout, stderr)
	case "release":
		return devcmd.Release(rest, stdout, stderr)
	case "source":
		return devcmd.Source(rest, stdout, stderr)
	case "hook":
		return devcmd.Hook(rest, stdout, stderr)
	case "worktree":
		return devcmd.Worktree(rest, stdout, stderr)
	case "verify":
		return devcmd.Verify(rest, stdout, stderr)
	}
	panic("devcmd test: no command " + args[0])
}
