package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/ops/hook"
	"github.com/andrewrong/foreman/internal/ops/verify"
)

// runVerify is `foreman verify` (D-225): the scoped checks a change must pass
// before it is committed.
func runVerify(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("verify", flag.ContinueOnError)
	fs.SetOutput(stderr)
	full := fs.Bool("full", false, "print the whole log")
	plan := fs.Bool("plan", false, "print what would run, run nothing")
	dir := fs.String("dir", ".", "a directory inside the repository")
	base := fs.String("base", "", "base branch (overrides ops.toml)")
	if err := fs.Parse(args); err != nil || fs.NArg() != 0 {
		fmt.Fprintln(stderr, "usage: foreman verify [--full] [--plan] [--dir <path>] [--base <branch>]")
		return 2
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	return verify.Run(ctx, verify.Options{Dir: *dir, Base: *base, Full: *full, Plan: *plan, Clk: clock.Real()}, stdout, stderr)
}

// runHook is `foreman hook <name>` (D-225): Claude Code hook handlers.
func runHook(args []string, stdout, stderr io.Writer) int {
	if len(args) != 1 || args[0] != "pre-commit" {
		fmt.Fprintln(stderr, "usage: foreman hook pre-commit")
		return 2
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	return hook.PreCommit(ctx, os.Stdin, ".", stderr)
}
