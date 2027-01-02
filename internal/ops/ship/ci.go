package ship

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/andrewrong/foreman/internal/forge/shipci"
)

// Run is one CI workflow run as the forge reports it.
type Run = shipci.Run

// CI is the slice of the forge the wait needs.
type CI interface {
	Runs(ctx context.Context, branch string) ([]Run, error)
	Rerun(ctx context.Context, id int64) error
	FailedLogs(ctx context.Context, id int64) ([]string, error)
	FailedTests(ctx context.Context, id int64) ([]string, error)
}

// clockSkew tolerates the forge's clock running behind ours when comparing a
// run's creation time with the push time.
const clockSkew = time.Minute

// pick selects the run that belongs to this push: event push, the tested SHA,
// created since the push, highest run number.
func pick(runs []Run, tested string, pushedAt time.Time) (Run, bool) {
	var best Run
	found := false
	for _, r := range runs {
		if r.Event != "push" || (r.SHA != "" && r.SHA != tested) || r.Created.Before(pushedAt.Add(-clockSkew)) {
			continue
		}
		if !found || r.Number > best.Number {
			best, found = r, true
		}
	}
	return best, found
}

var errCITimeout = errors.New("CI did not finish in time")

// waitCI polls the CI branch until the run of this push finishes. A failed run
// is rerun once, after what failed in it is read; only a run_attempt above the failed one is trusted afterwards.
// The deadline (CITimeout after the push) covers the rerun as well.
func (s *Ship) waitCI(ctx context.Context, tested string, pushedAt time.Time, rec *Record) error {
	deadline := pushedAt.Add(s.CITimeout)
	reran, prevAttempt := false, 0
	for {
		runs, err := s.CI.Runs(ctx, s.CIBranch)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil {
			s.say("CI poll failed: %v", err)
		}
		if run, ok := pick(runs, tested, pushedAt); ok && err == nil && run.Status == "completed" && run.Attempt > prevAttempt {
			switch run.Conclusion {
			case "success":
				s.ciDuration(run)
				if reran {
					rec.Flaky = append(rec.Flaky, fmt.Sprintf("%s #%d", run.Name, run.Number))
					s.say("WARNING: CI passed only after a rerun (flaky): %s #%d", run.Name, run.Number)
				}
				return nil
			default:
				if reran {
					s.ciDuration(run)
					return s.ciFailure(ctx, run)
				}
				s.firstFailure(ctx, run, rec)
				s.say("CI run %d %s; rerunning once", run.ID, run.Conclusion)
				if err := s.CI.Rerun(ctx, run.ID); err != nil {
					return fmt.Errorf("rerun failed: %w (%v)", err, s.ciFailure(ctx, run))
				}
				reran, prevAttempt = true, run.Attempt
			}
		}
		if !s.Clock.Now().Before(deadline) {
			return errCITimeout
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-s.Clock.After(s.CIPoll):
		}
	}
}

// firstFailure says and records what failed in the attempt a rerun is about to
// replace (D-737): a rerun that passes leaves no other trace of it.
func (s *Ship) firstFailure(ctx context.Context, run Run, rec *Record) {
	names, err := s.CI.FailedTests(ctx, run.ID)
	if err != nil {
		s.say("cannot read what failed in CI run %d: %v", run.ID, err)
		return
	}
	for _, n := range names {
		s.say("  first attempt failed: %s", n)
	}
	rec.CIFailed = append(rec.CIFailed, names...)
}

// ciDuration prints how long the deciding CI run took, when the forge said.
func (s *Ship) ciDuration(run Run) {
	if run.Started.IsZero() || run.Updated.Before(run.Started) {
		return
	}
	d := run.Updated.Sub(run.Started).Round(time.Second)
	s.say("CI 用时 %dm%ds", int(d.Minutes()), int(d.Seconds())%60)
}

func (s *Ship) ciFailure(ctx context.Context, run Run) error {
	logs, _ := s.CI.FailedLogs(ctx, run.ID)
	for _, l := range logs {
		s.say("  %s", l)
	}
	return fmt.Errorf("CI run %d concluded %s", run.ID, run.Conclusion)
}

func lines(s string) []string {
	var out []string
	for _, l := range strings.Split(strings.TrimSpace(s), "\n") {
		if l != "" {
			out = append(out, l)
		}
	}
	return out
}
