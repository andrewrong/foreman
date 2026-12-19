package toolwire

import (
	"context"
	"fmt"
	"io"

	"github.com/andrewrong/foreman/internal/api/client"
)

const cliUsage = "usage: foreman tools [list] | foreman tools set <tool> <version>"

// RunCLI is `foreman tools` (D-537) over the daemon's socket: the central tool
// version table, and a manual set of one version. It returns the exit code:
// 0 on success, 1 when the daemon refuses or cannot be reached, 2 on a
// malformed command (the daemon is not called).
func RunCLI(args []string, socket string, stdout, stderr io.Writer) int {
	op, tool, version := "list", "", ""
	switch {
	case len(args) == 0 || len(args) == 1 && args[0] == "list":
	case len(args) == 3 && args[0] == "set" && args[1] != "" && args[2] != "":
		op, tool, version = "set", args[1], args[2]
	default:
		fmt.Fprintln(stderr, cliUsage)
		return 2
	}
	msg, err := client.Tools(context.Background(), socket, op, tool, version)
	if err != nil {
		fmt.Fprintf(stderr, "foreman tools: %v\n", err)
		return 1
	}
	fmt.Fprintln(stdout, msg)
	return 0
}
