package sched

import (
	"context"
	"fmt"
)

// Project share (D-211) and quota scarcity (D-210) in the dispatch loop.
//
// The candidates arrive in the one order of D-189. Within one project that
// order stands. Across projects the next candidate is taken by stride
// scheduling: every project has a pass value, the project with the lowest pass
// that still has a candidate goes next, and a session that really starts
// advances its project's pass by strideUnit/share. Equal shares thus
// alternate; shares 1 and 3 give 1:3. A P0 (effective level 0) candidate of
// any project goes first and is not held back by shares.

// strideUnit is large enough that dividing it by a share of 1..100 loses
// nothing that matters.
const strideUnit int64 = 1_000_000

// picker hands out candidates one by one in the order described above.
type picker struct {
	s     *Scheduler
	p0    []cand
	names []string // projects with candidates, in the order of their first candidate
	rest  map[string][]cand
}

func (s *Scheduler) newPicker(cands []cand) *picker {
	p := &picker{s: s, rest: map[string][]cand{}}
	for _, c := range cands {
		if c.level == 0 {
			p.p0 = append(p.p0, c)
			continue
		}
		n := s.nameOf(c.reqID)
		if _, ok := p.rest[n]; !ok {
			p.names = append(p.names, n)
		}
		p.rest[n] = append(p.rest[n], c)
	}
	s.mu.Lock()
	if s.pass == nil {
		s.pass = map[string]int64{}
	}
	for _, n := range p.names { // an idle project is not owed the sessions it did not ask for
		s.pass[n] = max(s.pass[n], s.vtime)
	}
	s.mu.Unlock()
	return p
}

// next removes and returns the next candidate; false when none is left.
func (p *picker) next() (cand, bool) {
	if len(p.p0) > 0 {
		c := p.p0[0]
		p.p0 = p.p0[1:]
		return c, true
	}
	p.s.mu.Lock()
	defer p.s.mu.Unlock()
	best := ""
	for _, n := range p.names {
		if len(p.rest[n]) == 0 {
			continue
		}
		if best == "" || p.s.pass[n] < p.s.pass[best] ||
			p.s.pass[n] == p.s.pass[best] && p.rest[n][0].before(p.rest[best][0]) {
			best = n
		}
	}
	if best == "" {
		return cand{}, false
	}
	c := p.rest[best][0]
	p.rest[best] = p.rest[best][1:]
	return c, true
}

// chargeShare records that a session of reqID's project started.
func (s *Scheduler) chargeShare(reqID string) {
	n := s.nameOf(reqID)
	w := int64(1)
	if p := s.pj(reqID); p != nil && p.Share > 1 {
		w = int64(p.Share)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.pass == nil {
		s.pass = map[string]int64{}
	}
	s.vtime = max(s.vtime, s.pass[n])
	s.pass[n] += strideUnit / w
}

// scarce reports whether the model quota is scarce now (D-210).
func (s *Scheduler) scarce() bool { return s.d.Scarce != nil && s.d.Scarce() }

// scarceHolds is true for a candidate that must wait while the quota is
// scarce: only effective priority P0 and P1 go on.
func (s *Scheduler) scarceHolds(c cand) bool { return c.level > 1 && s.scarce() }

// launchHold says why a session of stepID may not be started now: "halt" while
// the breaker or a usage-limit pause is open (D-110), "quota-scarce" for a
// step below P1 while the quota is scarce (D-210), else "".
func (s *Scheduler) launchHold(ctx context.Context, stepID string) string {
	if s.halted() {
		return "halt"
	}
	if !s.scarce() {
		return ""
	}
	st, err := s.loadStep(ctx, stepID)
	if err != nil {
		return "" // not a step (a planner or rescuer Run): D-110 alone holds it
	}
	req, err := s.loadReq(ctx, st.ReqID)
	if err != nil {
		return ""
	}
	if s.effLevel(req.ID, req.Priority, st.QueuedAt) > 1 {
		return "quota-scarce"
	}
	return ""
}

// dispatchCand sends one candidate of the dispatch loop to its handler, unless
// the quota is scarce and it is below P1 (D-210), and charges the project's
// share when a session took a slot (D-211; a step charges in dispatchStep).
func (s *Scheduler) dispatchCand(ctx context.Context, c cand) (did bool, err error) {
	if s.scarceHolds(c) {
		if c.step != nil {
			s.noteCause(c.reqID, c.step.ID, "queue", "quota-scarce")
		}
		return false, nil
	}
	switch {
	case c.plan != nil:
		did, err = s.reconcilePlanner(ctx, *c.plan)
		if err != nil {
			err = fmt.Errorf("sched: planner run %s of %s: %w", c.plan.ID, c.plan.ReqID, err)
		}
	case c.rescue != nil:
		did, err = s.reconcileRescuer(ctx, *c.rescue)
		if err != nil {
			err = fmt.Errorf("sched: rescuer run %s of %s: %w", c.rescue.ID, c.rescue.ReqID, err)
		}
	default:
		did, err = s.dispatchStep(ctx, *c.step)
		if err != nil {
			err = fmt.Errorf("sched: dispatch %s: %w", c.step.ID, err)
		}
	}
	if did && c.step == nil {
		s.chargeShare(c.reqID)
	}
	return did, err
}
