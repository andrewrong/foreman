package sched

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/andrewrong/foreman/internal/pipeline/recover"
)

// tmpSweepEvery is how often a Tick looks at the tmp root again (D-569).
const tmpSweepEvery = 10 * time.Minute

// sweepTmp reclaims what dead processes left under the tmp root, at most every
// tmpSweepEvery, and logs how full the root is (D-569). It never fails and
// never holds a Tick back: a failed look is retried at the next interval.
func (s *Scheduler) sweepTmp(ctx context.Context) (bool, error) {
	if s.d.TmpRoot == "" {
		return false, nil
	}
	now := s.d.Clock.Now()
	s.mu.Lock()
	due := s.tmpSwept.IsZero() || now.Sub(s.tmpSwept) >= tmpSweepEvery
	if due {
		s.tmpSwept = now
	}
	s.mu.Unlock()
	if !due {
		return false, nil
	}
	live, err := recover.LiveRuns(ctx, s.d.DB)
	if err != nil {
		s.logf("tmp sweep: live runs: %v", err)
		return false, nil
	}
	removed, err := recover.ReclaimTmp(s.d.TmpRoot, s.d.Home, live, now)
	if err != nil {
		s.logf("tmp sweep of %s: %v", s.d.TmpRoot, err)
	}
	usage := "free share unknown"
	if free, ok := recover.TmpFreePercent(s.d.TmpRoot); ok {
		usage = fmt.Sprintf("%d%% free", free)
	}
	s.logf("tmp root %s: %s, reclaimed %d leftover director(ies) %s", s.d.TmpRoot, usage, len(removed), strings.Join(removed, " "))
	return len(removed) > 0, nil
}
