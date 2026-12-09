package sched

import (
	"time"
)

// D-119: GitHub polling of a step waiting for CI (and of a merge in progress)
// does not follow the daemon tick. The state lives in memory: after a restart
// the first poll of a step is immediate and its "waiting for 15 minutes"
// clock starts again, which only costs one early poll and one idempotent push.
const (
	pollInterval     = 60 * time.Second  // between two polls of one step
	pollSlowInterval = 180 * time.Second // once the step has waited pollSlowAfter
	pollSlowAfter    = 15 * time.Minute
)

// PollConfig overrides the intervals above (runtime.toml pipeline.poll_*,
// CF-11, D-362). A zero Interval or SlowInterval keeps its default; SlowAfter
// zero keeps the default too (the composition root passes validated values).
type PollConfig struct {
	Interval, SlowInterval, SlowAfter time.Duration
}

// pollCfg is Deps.Poll with the defaults filled in.
func (s *Scheduler) pollCfg() PollConfig {
	p := s.d.Poll
	if p.Interval <= 0 {
		p.Interval = pollInterval
	}
	if p.SlowInterval <= 0 {
		p.SlowInterval = pollSlowInterval
	}
	if p.SlowAfter <= 0 {
		p.SlowAfter = pollSlowAfter
	}
	return p
}

// Kinds of wait: a step that moves to another kind starts a fresh record.
const (
	pollCI    = "ci"    // waiting(ci) of an integrate step
	pollMerge = "merge" // running(merge)
	pollQuota = "quota" // base-health refresh of a waiting(quota) merge step
)

// pollRec is what the throttle remembers about one step.
type pollRec struct {
	kind   string
	since  time.Time // start of the current wait; a head change or PR event restarts it
	last   time.Time // last poll
	pushed string    // head sha of the last successful push ("" = none in this process)
}

// pollRecord returns the record of a step, creating it for a new kind.
// The caller holds s.mu.
func (s *Scheduler) pollRecord(stepID, kind string) *pollRec {
	if s.polls == nil {
		s.polls = map[string]*pollRec{}
	}
	r := s.polls[stepID]
	if r == nil || r.kind != kind {
		r = &pollRec{kind: kind}
		s.polls[stepID] = r
	}
	return r
}

// pollDue reports whether the step may poll GitHub now. A step never polled
// in this process, and a step whose deadline has passed (the reconciler must
// see the deadline events S37, S38, S45, S48 on time), always may.
func (s *Scheduler) pollDue(st stepRow, kind string) bool {
	now := s.d.Clock.Now()
	s.mu.Lock()
	defer s.mu.Unlock()
	r := s.pollRecord(st.ID, kind)
	if r.last.IsZero() || s.deadlinePassed(st) {
		return true
	}
	p := s.pollCfg()
	gap := p.Interval
	if now.Sub(r.since) >= p.SlowAfter {
		gap = p.SlowInterval
	}
	return now.Sub(r.last) >= gap
}

// pollMark records a poll made now; restart is true for a head change or a
// PR event, which brings the interval back to pollInterval.
func (s *Scheduler) pollMark(stepID, kind string, restart bool) {
	now := s.d.Clock.Now()
	s.mu.Lock()
	defer s.mu.Unlock()
	r := s.pollRecord(stepID, kind)
	if r.since.IsZero() || restart {
		r.since = now
	}
	r.last = now
}

// pollRestart restarts the wait of a step without a poll (a new push).
func (s *Scheduler) pollRestart(stepID, kind string) {
	now := s.d.Clock.Now()
	s.mu.Lock()
	defer s.mu.Unlock()
	s.pollRecord(stepID, kind).since = now
}

func (s *Scheduler) pushedHead(stepID string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if r := s.polls[stepID]; r != nil {
		return r.pushed
	}
	return ""
}

func (s *Scheduler) setPushed(stepID, kind, head string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.pollRecord(stepID, kind).pushed = head
}

// prunePolls forgets the steps that no longer wait.
func (s *Scheduler) prunePolls(active map[string]bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for id := range s.polls {
		if !active[id] {
			delete(s.polls, id)
		}
	}
}
