// Command foreman is the command line entry point.
package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/andrewrong/foreman/internal/api/client"
	"github.com/andrewrong/foreman/internal/app"
	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/sandbox/launch"
)

// version is overridden at build time with -ldflags "-X main.version=...".
var version = "dev"

func main() {
	launch.MaybeRunSession()
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

func run(args []string, stdout, stderr io.Writer) int {
	if len(args) == 1 && args[0] == "version" {
		fmt.Fprintf(stdout, "foreman %s\n", version)
		return 0
	}
	if len(args) > 0 && args[0] == "daemon" {
		fs := flag.NewFlagSet("daemon", flag.ContinueOnError)
		fs.SetOutput(stderr)
		tick := fs.Duration("tick", app.DefaultTick, "pause between scheduler rounds")
		if err := fs.Parse(args[1:]); err != nil || fs.NArg() != 0 || *tick <= 0 {
			fmt.Fprintln(stderr, "usage: foreman daemon [--tick <duration>]")
			return 2
		}
		return app.RunDaemon(context.Background(), os.Getenv("FOREMAN_HOME"), *tick, stdout, stderr)
	}
	if len(args) == 1 && args[0] == "status" {
		home := os.Getenv("FOREMAN_HOME")
		if home == "" {
			fmt.Fprintln(stderr, "foreman status: FOREMAN_HOME is not set")
			return 1
		}
		if err := client.Status(context.Background(), home, clock.Real(), time.Local, stdout); err != nil {
			fmt.Fprintf(stderr, "foreman status: %v\n", err)
			return 1
		}
		return 0
	}
	fmt.Fprintln(stderr, "usage: foreman version | daemon | status")
	return 2
}
