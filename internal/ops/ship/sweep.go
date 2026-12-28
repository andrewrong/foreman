package ship

import (
	"bytes"
	"context"
	"os/exec"
	"strings"
	"time"

	"github.com/andrewrong/foreman/internal/ops"
)

// defaultSweepIdle is how long a worktree must be untouched before the sweep
// may remove it (D-450 default).
const defaultSweepIdle = 6 * time.Hour

// sweep tidies the stale agent worktrees after a successful ship (D-452): the
// in-process ops sweep, then the optional ship.cleanup_command. Only "removed"
// lines are shown and a failing sweep is a warning, never a failed ship.
func (s *Ship) sweep(ctx context.Context) {
	s.sweepWorktrees(ctx)
	s.sweepCommand(ctx)
}

func (s *Ship) sweepWorktrees(ctx context.Context) {
	run := s.Sweeper
	if run == nil {
		run = ops.SweepWorktrees
	}
	var buf bytes.Buffer
	err := run(ctx, ops.SweepOptions{Repo: s.Git.Dir, Target: "origin/" + s.Dev, Idle: defaultSweepIdle, Apply: true, Clk: s.Clock}, &buf)
	s.sayRemoved(buf.String())
	if err != nil {
		s.say("worktree sweep failed: %v", err)
	}
}

// sweepCommand runs the configured worktree sweeper (ship.cleanup_command) in
// the repo. It is off when nothing is configured.
func (s *Ship) sweepCommand(ctx context.Context) {
	if len(s.CleanupCmd) == 0 {
		return
	}
	cmd := exec.CommandContext(ctx, s.CleanupCmd[0], s.CleanupCmd[1:]...)
	cmd.Dir = s.Git.Dir
	cmd.Env = append(cmd.Environ(), s.Git.Env...)
	out, err := cmd.CombinedOutput()
	s.sayRemoved(string(out))
	if err != nil {
		s.say("worktree sweep failed: %v", err)
	}
}

func (s *Ship) sayRemoved(out string) {
	for _, l := range lines(out) {
		if strings.HasPrefix(l, "removed ") || strings.HasPrefix(l, "deleted branch ") {
			s.say("%s", l)
		}
	}
}
