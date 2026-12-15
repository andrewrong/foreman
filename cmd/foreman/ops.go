package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/ops"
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

// runWorktree is `foreman worktree sweep` (D-450): remove stale agent
// worktrees; a dry run unless --apply.
func runWorktree(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("worktree sweep", flag.ContinueOnError)
	fs.SetOutput(stderr)
	repo := fs.String("repo", ".", "a directory inside the repository")
	under := fs.String("under", ops.DefaultSweepUnder, "subdirectory of the main worktree whose worktrees are swept")
	idle := fs.Duration("idle", 6*time.Hour, "keep worktrees with a file modified within this long")
	leftovers := fs.String("leftovers", "", "where patches of removed dirty worktrees go (default <repo>/.local/worktree-leftovers)")
	apply := fs.Bool("apply", false, "remove (default: only report)")
	if len(args) == 0 || args[0] != "sweep" || fs.Parse(args[1:]) != nil || fs.NArg() != 0 || *idle <= 0 {
		fmt.Fprintln(stderr, "usage: foreman worktree sweep [--repo <dir>] [--under <subdir>] [--idle <duration>] [--leftovers <dir>] [--apply]")
		return 2
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	err := ops.SweepWorktrees(ctx, ops.SweepOptions{Repo: *repo, Under: *under, Leftovers: *leftovers, Idle: *idle, Apply: *apply, Clk: clock.Real()}, stdout)
	if err != nil {
		fmt.Fprintln(stderr, "worktree sweep:", err)
		return 1
	}
	return 0
}
