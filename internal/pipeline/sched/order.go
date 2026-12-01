package sched

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/andrewrong/foreman/internal/pipeline/lifecycle"
	"github.com/andrewrong/foreman/internal/pipeline/sched/rows"
	"github.com/andrewrong/foreman/internal/resource/gate"
	"github.com/andrewrong/foreman/internal/spec/model"
)

// agingStep is the queue wait that raises a P2 or P3 step one priority level
// (D-187). The effective priority is computed, never stored, and never rises
// above P1.
const agingStep = 12 * time.Hour

// Candidate classes of the dispatch order (D-189): the nearer a step is to done,
// the earlier it takes a slot.
const (
	classMerge  = iota
	classFinish // review, check, fix, rescue
	classStartedCode
	classNew // new code, planning
)

func levelOf(p string) int {
	switch p {
	case "P0":
		return 0
	case "P1":
		return 1
	case "P3":
		return 3
	}
	return 2
}

func gatePriority(level int) gate.Priority {
	switch level {
	case 0:
		return gate.P0
	case 1:
		return gate.P1
	case 3:
		return gate.P3
	}
	return gate.P2
}

// effLevel is the effective priority level (0 = P0) of a requirement whose step
// or run has waited since `since` (zero: not waiting, so no aging, as for a step
// waiting on dependencies). A requirement that others wait for is no lower than
// the highest of its waiters (D-188).
func (s *Scheduler) effLevel(reqID, base string, since time.Time) int {
	l := levelOf(base)
	if l >= 2 && !since.IsZero() {
		if n := int(s.d.Clock.Now().Sub(since) / agingStep); n > 0 {
			l = max(l-n, 1)
		}
	}
	s.mu.Lock()
	f, ok := s.floors[reqID]
	s.mu.Unlock()
	if ok && f < l {
		l = f
	}
	return l
}

// effPriority is the Gate priority of a demand made by reqID.
func (s *Scheduler) effPriority(reqID, base string, since time.Time) gate.Priority {
	return gatePriority(s.effLevel(reqID, base, since))
}

// refreshFloors recomputes, once per Tick, the priority floor every unfinished
// prerequisite inherits from the requirements waiting for it, transitively.
func (s *Scheduler) refreshFloors(ctx context.Context) error {
	type waiter struct {
		id    string
		level int
		after []model.After
	}
	var ws []waiter
	err := s.d.DB.Read(ctx, func(tx *sql.Tx) error {
		rs, err := tx.QueryContext(ctx, `SELECT id, priority, after FROM requirements r WHERE status = 'submitted' AND after <> '[]'
			AND COALESCE(dropped_reason, '') = ''
			AND NOT (EXISTS (SELECT 1 FROM pull_requests WHERE req_id = r.id) AND NOT EXISTS (SELECT 1 FROM pull_requests WHERE req_id = r.id AND state <> 'merged'))`)
		if err != nil {
			return err
		}
		defer rs.Close()
		for rs.Next() {
			var w waiter
			var prio, raw string
			if err := rs.Scan(&w.id, &prio, &raw); err != nil {
				return err
			}
			if err := json.Unmarshal([]byte(raw), &w.after); err != nil {
				return err
			}
			w.level = levelOf(prio)
			ws = append(ws, w)
		}
		return rs.Err()
	})
	if err != nil {
		return err
	}
	floors := map[string]int{}
	for changed := true; changed; {
		changed = false
		for _, w := range ws {
			l := w.level
			if f, ok := floors[w.id]; ok && f < l {
				l = f
			}
			for _, e := range w.after {
				if cur, ok := floors[e.Req]; !ok || l < cur {
					floors[e.Req] = l
					changed = true
				}
			}
		}
	}
	s.mu.Lock()
	s.floors = floors
	s.mu.Unlock()
	return nil
}

// cand is one thing that wants a session slot (or another lease) this Tick.
type cand struct {
	level, class, seq, num int
	since                  time.Time
	reqID                  string
	step                   *stepRow
	plan                   *lifecycle.PlannerRun
	rescue                 *lifecycle.RescuerRun
}

// before is the dispatch order of D-189: effective priority, then class, then
// longer wait, then requirement number (numeric: R-x-100 after R-x-44), then seq.
func (a cand) before(b cand) bool {
	if a.level != b.level {
		return a.level < b.level
	}
	if a.class != b.class {
		return a.class < b.class
	}
	if a.since.IsZero() != b.since.IsZero() {
		return !a.since.IsZero() // an unknown wait counts as the shortest
	}
	if !a.since.Equal(b.since) {
		return a.since.Before(b.since)
	}
	if a.num != b.num {
		return a.num < b.num
	}
	if a.reqID != b.reqID {
		return a.reqID < b.reqID
	}
	return a.seq < b.seq
}

// reqNum is the trailing number of a requirement id (R-x-44 is 44).
func reqNum(id string) int {
	n, _ := strconv.Atoi(id[strings.LastIndexByte(id, '-')+1:])
	return n
}

func stepClass(st stepRow) int {
	switch {
	case st.Stage == "merge":
		return classMerge
	case st.Stage != "code" || st.Type == "fix":
		return classFinish
	case st.Started:
		return classStartedCode
	}
	return classNew
}

// candidates lists, in the one dispatch order, the queued steps and the planner
// and rescuer Runs that hold no lease yet (a Run with a lease is driven by its
// own phase: it already has its slot).
func (s *Scheduler) candidates(ctx context.Context, steps []stepRow) ([]cand, error) {
	out, stepErr := s.stepCands(ctx, steps) // a step that cannot be read is reported, the rest still go
	plans, err := s.leaselessPlans(ctx)
	if err != nil {
		return nil, err
	}
	for i := range plans {
		c, err := s.runCand(ctx, plans[i].ID, plans[i].ReqID, classNew)
		if err != nil {
			return nil, err
		}
		c.plan = &plans[i]
		out = append(out, c)
	}
	rescues, err := s.leaselessRescues(ctx)
	if err != nil {
		return nil, err
	}
	for i := range rescues {
		c, err := s.runCand(ctx, rescues[i].ID, rescues[i].ReqID, classFinish)
		if err != nil {
			return nil, err
		}
		c.rescue = &rescues[i]
		out = append(out, c)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].before(out[j]) })
	return out, stepErr
}

// stepCands are the steps as candidates of the dispatch order. A step whose
// requirement cannot be read is left out and named in the error; the others
// are still returned.
func (s *Scheduler) stepCands(ctx context.Context, steps []stepRow) ([]cand, error) {
	var out []cand
	var errs []error
	for i := range steps {
		st := steps[i]
		req, err := s.loadReq(ctx, st.ReqID)
		if err != nil {
			errs = append(errs, fmt.Errorf("sched: order %s: %w", st.ID, err))
			if ctx.Err() != nil {
				break
			}
			continue
		}
		out = append(out, cand{level: s.effLevel(req.ID, req.Priority, st.QueuedAt), class: stepClass(st), seq: st.Seq,
			since: st.QueuedAt, reqID: req.ID, num: reqNum(req.ID), step: &steps[i]})
	}
	return out, errors.Join(errs...)
}

// inOrder sorts steps into the dispatch order (D-189), for the phases that
// send events to many steps in one Tick (wake) so that they too go by priority.
func (s *Scheduler) inOrder(ctx context.Context, steps []stepRow) ([]stepRow, error) {
	cs, err := s.stepCands(ctx, steps)
	sort.SliceStable(cs, func(i, j int) bool { return cs[i].before(cs[j]) })
	out := make([]stepRow, len(cs))
	for i, c := range cs {
		out[i] = *c.step
	}
	return out, err // the steps that could be ordered, and the error for those that could not
}

func (s *Scheduler) runCand(ctx context.Context, runID, reqID string, class int) (cand, error) {
	req, err := s.loadReq(ctx, reqID)
	if err != nil {
		return cand{}, err
	}
	var started string
	err = s.d.DB.Read(ctx, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, `SELECT started_at FROM runs WHERE id = ?`, runID).Scan(&started)
	})
	if err != nil {
		return cand{}, err
	}
	since, _ := time.Parse(rows.TimeLayout, started)
	// D-187 ④ ages queued steps only: a planner or rescuer Run does not age, so
	// its level matches the Gate priority it demands (zero since); the wait
	// still breaks ties.
	return cand{level: s.effLevel(reqID, req.Priority, time.Time{}), class: class, since: since, reqID: reqID, num: reqNum(reqID)}, nil
}

// leaselessPlans are the open planner Runs that have no slot yet.
func (s *Scheduler) leaselessPlans(ctx context.Context) ([]lifecycle.PlannerRun, error) {
	if !s.anyPlan() {
		return nil, nil
	}
	runs, err := s.planning().OpenRuns(ctx, func(reqID string) bool { p := s.pj(reqID); return p != nil && p.Plan != nil && p.Open() })
	return slicesDeleteLeased(s, runs, func(r lifecycle.PlannerRun) string { return r.ID }), err
}

// leaselessRescues are the open rescuer Runs that have no slot yet.
func (s *Scheduler) leaselessRescues(ctx context.Context) ([]lifecycle.RescuerRun, error) {
	if !s.anyRescue() {
		return nil, nil
	}
	runs, err := lifecycle.OpenRescuerRuns(ctx, s.d.DB, func(reqID string) bool { p := s.pj(reqID); return p != nil && p.Rescue != nil && p.Open() })
	return slicesDeleteLeased(s, runs, func(r lifecycle.RescuerRun) string { return r.ID }), err
}

func slicesDeleteLeased[T any](s *Scheduler, runs []T, id func(T) string) []T {
	var out []T
	for _, r := range runs {
		if s.peekLease(id(r)) == nil {
			out = append(out, r)
		}
	}
	return out
}
