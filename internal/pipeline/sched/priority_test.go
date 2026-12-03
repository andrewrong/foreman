package sched

import (
	"testing"
	"time"
)

// test:priority-aging-raises-p2-p3-up-to-p1 (D-187): each 12 hours of queue wait
// raises a P2 or P3 requirement one level, never above P1; P0 and P1 stay as they
// are; a requirement that does not wait (zero since) does not age. Only the
// injected clock counts.
func TestPriorityAgingRaisesP2P3UpToP1(t *testing.T) {
	s, _ := multiEnv(t, newTestProject().project("a"))
	start := s.d.Clock.Now()
	for _, tc := range []struct {
		base  string
		wait  time.Duration
		level int
	}{
		{"P2", 11 * time.Hour, 2}, {"P2", 12 * time.Hour, 1}, {"P2", 100 * time.Hour, 1},
		{"P3", 12 * time.Hour, 2}, {"P3", 24 * time.Hour, 1}, {"P3", 72 * time.Hour, 1},
		{"P1", 100 * time.Hour, 1}, {"P0", 100 * time.Hour, 0},
	} {
		if got := s.effLevel("R-a-1", tc.base, start.Add(-tc.wait)); got != tc.level {
			t.Errorf("%s waited %v: level %d, want %d", tc.base, tc.wait, got, tc.level)
		}
	}
	if got := s.effLevel("R-a-1", "P3", time.Time{}); got != 3 {
		t.Errorf("a requirement that does not wait must not age: level %d", got)
	}
}
