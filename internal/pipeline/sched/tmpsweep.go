package sched

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"time"

	"github.com/andrewrong/foreman/internal/pipeline/recover"
	"github.com/andrewrong/foreman/internal/shorttmp"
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
	s.logf("tmp root %s: %s, reclaimed %d leftover director(ies) %s", s.d.TmpRoot, recover.TmpUsage(s.d.TmpRoot), len(removed), strings.Join(removed, " "))
	files, freed, left, terr := recover.TrimGoCache(s.d.TmpRoot, now, s.d.GoCacheMaxBytes)
	if errors.Is(terr, shorttmp.ErrGoCacheInUse) {
		s.warnTrimSkipped(now)
		return len(removed) > 0, nil
	}
	s.mu.Lock()
	s.goCacheSkipSince = time.Time{}
	s.mu.Unlock()
	if terr != nil {
		s.logf("go cache trim of %s: %v", s.d.TmpRoot, terr)
	}
	if files > 0 {
		s.logf("go cache trim: removed %d entries (unused for over a day, or the oldest while over the size cap), freed %d bytes, %d bytes of entries left", files, freed, left)
	}
	if max := s.d.GoCacheMaxBytes; max > 0 && left > max {
		s.logf("WARNING go cache over its cap after trim: %d bytes of entries left, cap %d; the rest are too recent to be safe to remove (a build may be using them) and are kept", left, max)
	}
	return len(removed) > 0, nil
}

// warnTrimSkipped records that this tick's Go cache trim found the cache in use
// (D-599; nothing was deleted). Once that has gone on for shorttmp.GoCacheSkipWarn
// and the cache is over its cap, it logs a WARNING, every tick.
func (s *Scheduler) warnTrimSkipped(now time.Time) {
	s.mu.Lock()
	if s.goCacheSkipSince.IsZero() {
		s.goCacheSkipSince = now
	}
	since := s.goCacheSkipSince
	s.mu.Unlock()
	if now.Sub(since) < shorttmp.GoCacheSkipWarn {
		return
	}
	max := s.d.GoCacheMaxBytes
	if max <= 0 {
		max = shorttmp.GoCacheMaxBytes
	}
	if used := shorttmp.GoCacheBytes(filepath.Join(s.d.TmpRoot, "gocache")); used > max {
		s.logf("WARNING go cache trim skipped for %s: a process still holds the cache's in-use lock; %d bytes of entries, cap %d", now.Sub(since).Round(time.Minute), used, max)
	}
}
