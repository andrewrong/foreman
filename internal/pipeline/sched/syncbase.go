package sched

import (
	"context"
	"errors"

	"github.com/andrewrong/foreman/internal/pipeline/recover"
)

// syncBase brings the default branch into the session repo before the coder
// session of this Run launches (D-413). A requirement that was held (H5 spec
// conflict, retry answer) or whose `after` prerequisites merged since its
// session repo was cut would otherwise run on the old repository and find
// nothing changed. It runs once per Run, only while the session is not started,
// and before the coder sees anything. A failure is logged and the round goes on;
// a real conflict is logged the same way: the session repo then holds
// refs/foreman/default for the coder, and the check's base merge (D-154) raises
// the conflict path if the coder does not resolve it.
func (s *Scheduler) syncBase(ctx context.Context, p *Project, req reqRow, repo, runDir, runID string) {
	bs, ok := p.Workspace.(BaseSyncer)
	if !ok {
		return
	}
	if ph, err := recover.Inspect(s.d.Procs, runDir, s.d.Clock.Now()); err != nil || ph.Phase != recover.NotStarted {
		return
	}
	s.mu.Lock() // check and mark in one critical section: two entries of one Run sync once
	if s.based == nil {
		s.based = map[string]bool{}
	}
	done := s.based[runID]
	s.based[runID] = true
	s.mu.Unlock()
	if done {
		return
	}
	if err := bs.SyncBase(ctx, req.ID, repo, req.Branch); err != nil && !errors.Is(err, context.Canceled) {
		s.logf("bring the default branch into the session repo of %s before the coder round: %v", req.ID, err)
	}
}
