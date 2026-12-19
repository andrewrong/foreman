package sched

import (
	"context"
	"errors"
	"fmt"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/spec/model"
)

// checkRun is one L0 run in flight in this process (D-202). The check runs in its
// own goroutine so that it never blocks the Tick; a later Tick finds it done and
// ingests the result, like a finished session.
type checkRun struct {
	stepID string
	done   chan struct{}
	cancel context.CancelFunc
	ev     model.Event // valid once done is closed
	err    error
}

// driveCheck is the reconciler protocol of running(check): it starts the L0 run when
// this process has none for the Run, leaves a live one alone and returns the result of
// a finished one. The Gate lease (the l0-check slot) the caller holds bounds how many
// run at once. After a restart there is no entry: the check starts again from its
// inputs, as a session of a dead process is picked up again. The run is bounded by
// checkTimeout on the injected clock; the stage's context ending kills its process group.
func (s *Scheduler) driveCheck(ctx context.Context, stage CheckStage, job CheckJob) model.Outcome {
	s.mu.Lock()
	if s.checks == nil {
		s.checks = map[string]*checkRun{}
	}
	cr := s.checks[job.RunID]
	if cr == nil {
		// The Tick's context ends with the Tick; the run outlives it.
		cctx, cancel := clock.WithTimeout(context.WithoutCancel(ctx), s.d.Clock, checkTimeout)
		cr = &checkRun{stepID: job.StepID, done: make(chan struct{}), cancel: cancel}
		s.checks[job.RunID] = cr
		spawn := s.d.Spawn
		if spawn == nil {
			spawn = func(f func()) { go f() }
		}
		s.mu.Unlock()
		spawn(func() {
			ev, err := stage.Run(cctx, job)
			if err != nil && errors.Is(context.Cause(cctx), context.DeadlineExceeded) {
				err = fmt.Errorf("handler timed out after %s: %w", checkTimeout, err)
			}
			cancel()
			cr.ev, cr.err = ev, err
			close(cr.done)
		})
		s.mu.Lock()
	}
	defer s.mu.Unlock()
	select {
	case <-cr.done:
		delete(s.checks, job.RunID)
		if cr.err != nil {
			return fail(cr.err)
		}
		return model.Outcome{Event: &cr.ev}
	default:
		return model.Outcome{Idle: true} // still running: look again next Tick
	}
}

// checkInFlight reports whether this process holds an L0 run, executing or finished
// and not yet collected, for the Run.
func (s *Scheduler) checkInFlight(runID string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.checks[runID] != nil
}

// breakerOpen reports whether the global circuit breaker is open (D-110 1).
func (s *Scheduler) breakerOpen() bool { return s.d.Breaker != nil && s.d.Breaker() }

// pruneChecks cancels the L0 runs of steps that are no longer driven (dropped, failed
// elsewhere); active holds the ids of the steps reconcile drives.
func (s *Scheduler) pruneChecks(active map[string]bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for id, cr := range s.checks {
		if !active[cr.stepID] {
			cr.cancel()
			delete(s.checks, id)
		}
	}
}

// WaitChecks blocks until every L0 run this Scheduler started has ended. Tests use it
// to let a check finish between Ticks without sleeping.
func (s *Scheduler) WaitChecks() {
	s.mu.Lock()
	crs := make([]*checkRun, 0, len(s.checks))
	for _, cr := range s.checks {
		crs = append(crs, cr)
	}
	s.mu.Unlock()
	for _, cr := range crs {
		<-cr.done
	}
}
