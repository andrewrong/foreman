package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"

	"github.com/andrewrong/foreman/internal/api/client"
	"github.com/andrewrong/foreman/internal/api/server"
	"github.com/andrewrong/foreman/internal/app"
	stagecheck "github.com/andrewrong/foreman/internal/stage/check"
)

const l0Usage = "usage: foreman l0 run <plan.json> | foreman l0 try <project> -- <command> [args...]"

// runL0 is "foreman l0": the hidden "run <plan.json>", which the L0 script of a
// coder session calls back into (D-222), and "try <project> -- <command>", which
// the owner runs to see how a candidate L0 command fares (D-324).
func runL0(args []string, stdout, stderr io.Writer) int {
	if len(args) >= 1 && args[0] == "try" {
		return runL0Try(args[1:], stdout, stderr)
	}
	if len(args) != 2 || args[0] != "run" {
		fmt.Fprintln(stderr, l0Usage)
		return 2
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	return stagecheck.RunL0Script(ctx, args[1], stdout)
}

// runL0Try asks the daemon to run the command once on the project's default
// branch head in the project's check sandbox and prints the report. It changes
// no config and no state of the project.
func runL0Try(args []string, stdout, stderr io.Writer) int {
	if len(args) < 3 || args[0] == "" || args[1] != "--" {
		fmt.Fprintln(stderr, l0Usage)
		return 2
	}
	home := os.Getenv("FOREMAN_HOME")
	if home == "" {
		fmt.Fprintln(stderr, "foreman l0 try: FOREMAN_HOME is not set")
		return 1
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	msg, err := client.L0Try(ctx, server.SocketPath(home), args[0], args[2:])
	if err != nil {
		fmt.Fprintf(stderr, "foreman l0 try: %v\n", err)
		return 1
	}
	text, n, err := app.RedactSecrets(msg)
	if err != nil {
		fmt.Fprintf(stderr, "foreman l0 try: %v\n", err)
		return 1
	}
	_, _ = io.WriteString(stdout, text)
	if n > 0 {
		_, _ = io.WriteString(stdout, app.RedactNotice(n))
	}
	// The report is the only channel back: a failing run says "退出码：1".
	if strings.Contains(text, "\n退出码：1") {
		return 1
	}
	return 0
}
