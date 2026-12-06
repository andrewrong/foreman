package sched

import (
	"context"
	"errors"

	"github.com/andrewrong/foreman/internal/pipeline/recover"
)

// adoptRemote brings the requirement branch and the session repo to the tip on
// GitHub before the coder session of this Run launches (D-333): GitHub's
// update-branch (or a person) may have added commits there, and a coder that
// builds on the stale local tip only ends in a refused push. It runs once per
// Run, only for a requirement that has a pull request (its branch was pushed,
// so there is something to fetch), and only while the session is not started.
// A failure (no network, the remote branch deleted) is logged and the round
// goes on: the publish after it settles what it can and reports the rest.
func (s *Scheduler) adoptRemote(ctx context.Context, p *Project, req reqRow, repo, runDir, runID string) {
	ad, ok := p.Workspace.(Adopter)
	if !ok {
		return
	}
	s.mu.Lock()
	done := s.adopted[runID]
	s.mu.Unlock()
	if done {
		return
	}
	if ph, err := recover.Inspect(s.d.Procs, runDir, s.d.Clock.Now()); err != nil || ph.Phase != recover.NotStarted {
		return
	}
	pr, err := s.loadPRRow(ctx, req.ID)
	if err != nil || pr.Number == 0 {
		return
	}
	s.mu.Lock()
	if s.adopted == nil {
		s.adopted = map[string]bool{}
	}
	s.adopted[runID] = true
	s.mu.Unlock()
	if err := ad.AdoptRemote(ctx, req.ID, repo, req.Branch); err != nil && !errors.Is(err, context.Canceled) {
		s.logf("adopt remote branch of %s before the coder round: %v", req.ID, err)
	}
}
