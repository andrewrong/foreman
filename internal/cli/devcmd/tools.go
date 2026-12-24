package devcmd

import (
	"fmt"
	"github.com/andrewrong/foreman/internal/cli/clicore"
	"io"

	"github.com/andrewrong/foreman/internal/api/server"
	"github.com/andrewrong/foreman/internal/app/toolwire"
)

// Tools is `foreman tools` (D-537); the command itself is toolwire.RunCLI.
func Tools(args []string, stdout, stderr io.Writer) int {
	home, err := clicore.ForemanHome()
	if err != nil {
		fmt.Fprintf(stderr, "foreman tools: %v\n", err)
		return 1
	}
	return toolwire.RunCLI(args, server.SocketPath(home), stdout, stderr)
}
