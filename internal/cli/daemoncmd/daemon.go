// Package daemoncmd is the foreman daemon subcommand (D-611): it parses the
// flags and hands over to app.RunDaemon.
package daemoncmd

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"

	"github.com/andrewrong/foreman/internal/app"
)

// Run is `foreman daemon`; args excludes the subcommand name.
func Run(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("daemon", flag.ContinueOnError)
	fs.SetOutput(stderr)
	tick := fs.Duration("tick", app.DefaultTick, "pause between scheduler rounds")
	lockWait := fs.Duration("lock-wait", app.DefaultLockWait, "how long to wait for a previous foremand to release the home lock (0 fails at once)")
	if err := fs.Parse(args); err != nil || fs.NArg() != 0 || *tick <= 0 || *lockWait < 0 {
		fmt.Fprintln(stderr, "usage: foreman daemon [--tick <duration>] [--lock-wait <duration>]")
		return 2
	}
	return app.RunDaemon(context.Background(), os.Getenv("FOREMAN_HOME"), *tick, *lockWait, stdout, stderr)
}
