// Command foreman is the command line entry point.
package main

import (
	"bytes"
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/andrewrong/foreman/internal/api/client"
	"github.com/andrewrong/foreman/internal/api/server"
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
	return map[string]command{"version": runVersion, "daemon": runDaemon, "status": runStatus,
		"resume": runResume, "cancel": runCancel, "resume-all": runResumeAll, "req": runReq, "onboard": runOnboard}
}

const usage = "usage: foreman version | daemon | status | resume <req> | cancel <req> | resume-all | req add <project> <title> | onboard <project>"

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
	lockWait := fs.Duration("lock-wait", app.DefaultLockWait, "how long to wait for a previous foremand to release the home lock (0 fails at once)")
	if err := fs.Parse(args); err != nil || fs.NArg() != 0 || *tick <= 0 || *lockWait < 0 {
		fmt.Fprintln(stderr, "usage: foreman daemon [--tick <duration>] [--lock-wait <duration>]")
		return 2
	}
	return app.RunDaemon(context.Background(), os.Getenv("FOREMAN_HOME"), *tick, *lockWait, stdout, stderr)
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
	// Only the owner reads it: lines holding a secret are replaced, nothing else
	// (D-132).
	var raw bytes.Buffer
	if err := client.Status(context.Background(), home, clock.Real(), time.Local, &raw); err != nil {
		fmt.Fprintf(stderr, "foreman status: %v\n", err)
		return 1
	}
	text, n, err := app.RedactSecrets(raw.String())
	if err != nil {
		fmt.Fprintf(stderr, "foreman status: %v\n", err)
		return 1
	}
	_, _ = io.WriteString(stdout, text)
	if n > 0 {
		_, _ = io.WriteString(stdout, app.RedactNotice(n))
	}
	return 0
}

// runReq is `foreman req add <project> <title>` (D-124 ②): a requirement of a
// tracking-only project, created by the daemon.
func runReq(args []string, stdout, stderr io.Writer) int {
	if len(args) != 3 || args[0] != "add" || args[1] == "" || args[2] == "" {
		fmt.Fprintln(stderr, `usage: foreman req add <project> "<title>"`)
		return 2
	}
	return runSocket("req", func(ctx context.Context, socket string) (string, error) {
		return client.AddRequirement(ctx, socket, args[1], args[2])
	}, stdout, stderr)
}

// runOnboard is `foreman onboard <project>` (D-127): the daemon runs the
// onboarding privacy checks now and the report is printed by OB id. The text is
// for the owner, so only secrets are redacted from it (D-132).
func runOnboard(args []string, stdout, stderr io.Writer) int {
	if len(args) != 1 || args[0] == "" {
		fmt.Fprintln(stderr, "usage: foreman onboard <project>")
		return 2
	}
	home := os.Getenv("FOREMAN_HOME")
	if home == "" {
		fmt.Fprintln(stderr, "foreman onboard: FOREMAN_HOME is not set")
		return 1
	}
	msg, err := client.Onboard(context.Background(), server.SocketPath(home), args[0])
	if err != nil {
		fmt.Fprintf(stderr, "foreman onboard: %v\n", err)
		return 1
	}
	text, n, err := app.RedactSecrets(msg)
	if err != nil {
		fmt.Fprintf(stderr, "foreman onboard: %v\n", err)
		return 1
	}
	_, _ = io.WriteString(stdout, text)
	if n > 0 {
		_, _ = io.WriteString(stdout, app.RedactNotice(n))
	}
	return 0
}

// runResume and runCancel answer the held requirement's ask through the
// daemon's socket (D-110 3); they refuse when no daemon answers.
func runResume(args []string, stdout, stderr io.Writer) int {
	return runReqCommand("resume", client.Resume, args, stdout, stderr)
}

func runCancel(args []string, stdout, stderr io.Writer) int {
	return runReqCommand("cancel", client.Cancel, args, stdout, stderr)
}

func runResumeAll(args []string, stdout, stderr io.Writer) int {
	if len(args) != 0 {
		fmt.Fprintln(stderr, "usage: foreman resume-all")
		return 2
	}
	return runSocket("resume-all", func(ctx context.Context, socket string) (string, error) {
		return client.ResumeAll(ctx, socket)
	}, stdout, stderr)
}

func runReqCommand(name string, do func(ctx context.Context, socket, req string) (string, error), args []string, stdout, stderr io.Writer) int {
	if len(args) != 1 || args[0] == "" {
		fmt.Fprintf(stderr, "usage: foreman %s <requirement id>\n", name)
		return 2
	}
	return runSocket(name, func(ctx context.Context, socket string) (string, error) { return do(ctx, socket, args[0]) }, stdout, stderr)
}

func runSocket(name string, do func(ctx context.Context, socket string) (string, error), stdout, stderr io.Writer) int {
	home := os.Getenv("FOREMAN_HOME")
	if home == "" {
		fmt.Fprintf(stderr, "foreman %s: FOREMAN_HOME is not set\n", name)
		return 1
	}
	msg, err := do(context.Background(), server.SocketPath(home))
	if err != nil {
		fmt.Fprintf(stderr, "foreman %s: %v\n", name, err)
		return 1
	}
	fmt.Fprintln(stdout, msg)
	return 0
}
