package sched

import (
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
)

// D-362 / CF-11: the GitHub poll intervals come from Deps.Poll; an unset Poll
// keeps the D-119 defaults of 60s, then 180s once the step waited 15m.
func TestPollIntervalsAreConfigurable(t *testing.T) {
	t.Parallel()
	step := stepRow{ID: "S-1"}
	// due reports whether the step may poll after advancing the clock by wait
	// since the last poll.
	due := func(s *Scheduler, clk *clock.Fake, wait time.Duration) bool {
		clk.Advance(wait)
		return s.pollDue(step, pollCI)
	}
	run := func(p PollConfig) (*Scheduler, *clock.Fake) {
		clk := clock.NewFake(time.Unix(1_800_000_000, 0))
		s := &Scheduler{d: Deps{Clock: clk, Poll: p}}
		if !s.pollDue(step, pollCI) { // never polled in this process: always due
			t.Fatal("a step never polled was not due")
		}
		s.pollMark(step.ID, pollCI, false)
		return s, clk
	}

	s, clk := run(PollConfig{})
	if due(s, clk, 59*time.Second) || !due(s, clk, time.Second) {
		t.Error("defaults: want the second poll at 60s")
	}

	s, clk = run(PollConfig{Interval: 10 * time.Second, SlowInterval: 40 * time.Second, SlowAfter: time.Minute})
	if due(s, clk, 9*time.Second) || !due(s, clk, time.Second) {
		t.Error("configured: want the second poll at 10s")
	}
	// After SlowAfter the gap is the slow interval.
	s.pollMark(step.ID, pollCI, false)
	clk.Advance(2 * time.Minute)
	s.pollMark(step.ID, pollCI, false)
	if due(s, clk, 39*time.Second) || !due(s, clk, time.Second) {
		t.Error("configured: want the slow gap of 40s after waiting past SlowAfter")
	}
}
