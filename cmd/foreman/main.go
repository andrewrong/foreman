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

// command runs one subcommand; args excludes the subcommand name.
type command func(args []string, stdout, stderr io.Writer) int

// commands is the registry of subcommands: run dispatches through it and the
// leak table test (privguard P5) requires an entry for each name.
func commands() map[string]command {
	return map[string]command{"version": runVersion, "daemon": runDaemon, "status": runStatus}
}

const usage = "usage: foreman version | daemon | status"

func run(args []string, stdout, stderr io.Writer) int {
	if len(args) > 0 {
		if cmd, ok := commands()[args[0]]; ok {
			return cmd(args[1:], stdout, stderr)
		}
	}
	fmt.Fprintln(stderr, usage)
	return 2
}

func runVersion(args []string, stdout, stderr io.Writer) int {
	if len(args) != 0 {
		fmt.Fprintln(stderr, usage)
		return 2
	}
	fmt.Fprintf(stdout, "foreman %s\n", version)
	return 0
}

func runDaemon(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("daemon", flag.ContinueOnError)
	fs.SetOutput(stderr)
	tick := fs.Duration("tick", app.DefaultTick, "pause between scheduler rounds")
	if err := fs.Parse(args); err != nil || fs.NArg() != 0 || *tick <= 0 {
		fmt.Fprintln(stderr, "usage: foreman daemon [--tick <duration>]")
		return 2
	}
	return app.RunDaemon(context.Background(), os.Getenv("FOREMAN_HOME"), *tick, stdout, stderr)
}

func runStatus(args []string, stdout, stderr io.Writer) int {
	if len(args) != 0 {
		fmt.Fprintln(stderr, usage)
		return 2
	}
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
