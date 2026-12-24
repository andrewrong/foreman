package clicore

import (
	"context"
	"fmt"
	"io"

	"github.com/andrewrong/foreman/internal/api/server"
)

// RunSocket runs one call over the daemon socket of the foreman home and
// prints its answer or its error.
func RunSocket(name string, do func(ctx context.Context, socket string) (string, error), stdout, stderr io.Writer) int {
	home, err := ForemanHome()
	if err != nil {
		fmt.Fprintf(stderr, "foreman %s: %v\n", name, err)
		return 1
	}
	return RunSocketAt(name, server.SocketPath(home), do, stdout, stderr)
}

// RunSocketAt runs one call over the given socket and prints its answer or
// its error.
func RunSocketAt(name, socket string, do func(ctx context.Context, socket string) (string, error), stdout, stderr io.Writer) int {
	msg, err := do(context.Background(), socket)
	if err != nil {
		fmt.Fprintf(stderr, "foreman %s: %v\n", name, err)
		return 1
	}
	fmt.Fprintln(stdout, msg)
	return 0
}
