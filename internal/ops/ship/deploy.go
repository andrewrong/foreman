package ship

import (
	"context"
	"strings"
	"time"
)

const verifyPoll = 5 * time.Second

// deploy deploys the pushed commit, waits until the service reports it live and
// healthy, then cleans up the shipped worktrees.
func (s *Ship) deploy(ctx context.Context, rec *Record, sha string) int {
	s.save(rec, "deploy")
	if err := s.Deploy.Deploy(ctx); err != nil {
		if c, ok := interrupted(ctx, true); ok {
			return c
		}
		s.say("deploy failed: %v", err)
		return ExitDeploy
	}
	deadline := s.Clock.Now().Add(s.VerifyTimeout)
	for {
		if c, ok := interrupted(ctx, true); ok {
			return c
		}
		cur, err := s.Deploy.Current(ctx)
		if err == nil && cur.SHA == sha && cur.Healthy {
			s.say("deployed and healthy: %.7s", sha)
			s.dropWorktrees(context.Background())
			return ExitOK
		}
		if !s.Clock.Now().Before(deadline) {
			s.say("deploy not verified: live %.7s healthy=%v %s, expected %.7s", cur.SHA, cur.Healthy, cur.Detail, sha)
			return ExitDeploy
		}
		select {
		case <-ctx.Done():
		case <-s.Clock.After(verifyPoll):
		}
	}
}

// dropWorktrees removes the worktree and branch of every shipped task branch
// whose worktree is clean; a dirty one is kept and reported.
func (s *Ship) dropWorktrees(ctx context.Context) {
	out, _ := s.Git.Run(ctx, "worktree", "list", "--porcelain")
	trees := map[string]string{} // branch -> worktree path
	var path string
	for _, l := range lines(out) {
		switch {
		case strings.HasPrefix(l, "worktree "):
			path = strings.TrimPrefix(l, "worktree ")
		case strings.HasPrefix(l, "branch refs/heads/"):
			trees[strings.TrimPrefix(l, "branch refs/heads/")] = path
		}
	}
	for _, b := range s.Branches {
		if wt, ok := trees[b]; ok && wt != "" {
			st, err := Git{Dir: wt, Env: s.Git.Env}.Run(ctx, "status", "--porcelain")
			if err != nil || strings.TrimSpace(st) != "" {
				s.say("worktree kept (dirty): %s (%s)", wt, b)
				continue
			}
			_, _ = s.Git.Run(ctx, "worktree", "unlock", wt) // the agent harness locks its worktrees
			if _, err := s.Git.Run(ctx, "worktree", "remove", wt); err != nil {
				s.say("worktree kept: %s: %v", wt, err)
				continue
			}
			s.say("worktree removed (%s)", b)
		}
		if _, err := s.Git.Run(ctx, "branch", "-d", b); err != nil {
			s.say("branch %s kept: %v", b, err)
			continue
		}
		s.say("branch deleted (%s)", b)
	}
	_, _ = s.Git.Run(ctx, "worktree", "prune")
	s.sweep(ctx)
	if left := s.otherWorktrees(ctx); len(left) > 0 {
		s.say("worktrees left:\n  %s", strings.Join(left, "\n  "))
	}
}

// otherWorktrees lists the paths of the worktrees besides the main one.
func (s *Ship) otherWorktrees(ctx context.Context) []string {
	out, _ := s.Git.Run(ctx, "worktree", "list", "--porcelain")
	var left []string
	for _, l := range lines(out) {
		if p, ok := strings.CutPrefix(l, "worktree "); ok {
			left = append(left, p)
		}
	}
	if len(left) > 0 {
		left = left[1:] // git lists the main worktree first
	}
	return left
}
