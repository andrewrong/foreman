package ship

import (
	"context"
	"os/exec"
	"strings"
)

// sweep runs the configured worktree sweeper (ship.cleanup_command) in the repo
// and shows its "removed" lines. It is off when nothing is configured and never
// changes the exit code: a failing sweep is only reported.
func (s *Ship) sweep(ctx context.Context) {
	if len(s.CleanupCmd) == 0 {
		return
	}
	cmd := exec.CommandContext(ctx, s.CleanupCmd[0], s.CleanupCmd[1:]...)
	cmd.Dir = s.Git.Dir
	cmd.Env = append(cmd.Environ(), s.Git.Env...)
	out, err := cmd.CombinedOutput()
	for _, l := range lines(string(out)) {
		if strings.HasPrefix(l, "removed ") {
			s.say("%s", l)
		}
	}
	if err != nil {
		s.say("worktree sweep failed: %v", err)
	}
}
