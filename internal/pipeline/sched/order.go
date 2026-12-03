package sched

import (
	"context"
	"database/sql"
	"encoding/json"
	"time"

	"github.com/andrewrong/foreman/internal/resource/gate"
	"github.com/andrewrong/foreman/internal/spec/model"
)

// agingStep is the queue wait that raises a P2 or P3 step one priority level
// (D-187). The effective priority is computed, never stored, and never rises
// above P1.
const agingStep = 12 * time.Hour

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
