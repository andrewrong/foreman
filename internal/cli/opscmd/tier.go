package opscmd

import (
	"context"
	"fmt"
	"io"
	"strings"

	"github.com/andrewrong/foreman/internal/api/client"
	"github.com/andrewrong/foreman/internal/cli/clicore"
)

// Tier is `foreman tier [auto|high|normal]` (D-651): it switches which models
// the sessions started from now on use; without an argument it prints the mode,
// the tier in effect and why. The daemon holds the setting and refuses any other
// word.
func Tier(args []string, stdout, stderr io.Writer) int {
	if len(args) > 1 {
		fmt.Fprintln(stderr, "usage: foreman tier [auto|high|normal]")
		return 2
	}
	return clicore.RunSocket("tier", func(ctx context.Context, socket string) (string, error) {
		return client.Tier(ctx, socket, strings.Join(args, ""))
	}, stdout, stderr)
}
