package main

import (
	"fmt"
	"io"

	"github.com/andrewrong/foreman/internal/api/server"
	"github.com/andrewrong/foreman/internal/app/toolwire"
)

// runTools is `foreman tools` (D-537); the command itself is toolwire.RunCLI.
func runTools(args []string, stdout, stderr io.Writer) int {
	home, err := foremanHome()
	if err != nil {
		fmt.Fprintf(stderr, "foreman tools: %v\n", err)
		return 1
	}
	return toolwire.RunCLI(args, server.SocketPath(home), stdout, stderr)
}
