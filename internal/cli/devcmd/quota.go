package devcmd

import (
	"context"
	"fmt"
	"github.com/andrewrong/foreman/internal/cli/clicore"
	"io"
	"os"

	"github.com/andrewrong/foreman/internal/api/client"
	"github.com/andrewrong/foreman/internal/api/server"
	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/harness/claude"
	"github.com/andrewrong/foreman/internal/ops/window"
)

// Quota is `foreman quota statusline` (D-521): the command every window's
// statusLine setting runs. It always exits 0, so a daemon that is down never
// breaks the window's status line.
func Quota(args []string, stdout, stderr io.Writer) int {
	return QuotaAt(clock.Real(), args, stdout, stderr)
}

// QuotaAt is Quota with the time source injected (C-05).
func QuotaAt(clk clock.Clock, args []string, stdout, stderr io.Writer) int {
	if len(args) < 1 || args[0] != "statusline" {
		fmt.Fprintln(stderr, "usage: foreman quota statusline [--window <id>]  (reads claude's statusLine JSON on stdin)")
		return 2
	}
	id := ""
	if len(args) == 3 && args[1] == "--window" {
		id = args[2]
	}
	home, _ := clicore.ForemanHome() // "" when unset: the forward fails and is ignored
	window.StatusLine{Clock: clk, Window: id, TmpDir: os.TempDir(),
		Forward: func(ctx context.Context, ws []claude.StatusWindow) error {
			c := server.QuotaCommand{Harness: "claude", Source: id}
			for _, w := range ws {
				c.Windows = append(c.Windows, server.QuotaReading{Window: w.Window, UsedPct: w.UsedPct, ResetsAt: w.ResetsAt})
			}
			return client.Quota(ctx, server.SocketPath(home), c)
		}}.Run(os.Stdin, stdout)
	return 0
}
