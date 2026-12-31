package ship

import (
	"context"
	"errors"
	"strings"
)

// Nothing is pushed unless the privacy gate passed exactly that commit (D-715).
// No flag turns this off, and a run without a gate publishes nothing.

// cleared runs the gate over head, the commits after base being those the
// remote does not have yet, and reports the outcome.
func (s *Ship) cleared(ctx context.Context, base, head string) bool {
	err := errors.New("no privacy gate is set")
	if s.Privacy != nil {
		err = s.Privacy(ctx, s.Git.Dir, base, head)
	}
	if err != nil {
		s.say("privacy gate failed, nothing is pushed: %v", err)
	}
	s.verdict("privacy", err == nil)
	return err == nil
}

// head is the commit the private worktree is at.
func (s *Ship) head(ctx context.Context) (string, error) {
	out, err := s.Git.Run(ctx, "rev-parse", "HEAD")
	return strings.TrimSpace(out), err
}
