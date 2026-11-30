package sched

import (
	"context"
	"database/sql"
	"time"

	rw "github.com/andrewrong/foreman/internal/pipeline/sched/rows"
	"github.com/andrewrong/foreman/internal/pipeline/state"
	"github.com/andrewrong/foreman/internal/spec/model"
)

// wakeQueued sends deadline_passed (S09) to queued steps that waited longer
// than the queued deadline: the step stays queued and the owner gets one alert
// (D-153). The step is not touched otherwise; dispatch is still its exit.
func (s *Scheduler) wakeQueued(ctx context.Context) (bool, error) {
	steps, err := s.stepsIn(ctx, "queued")
	if err != nil {
		return false, err
	}
	progressed := false
	now := s.d.Clock.Now()
	for _, st := range steps {
		if st.Deadline.IsZero() || now.Before(st.Deadline) {
			continue
		}
		out, err := s.apply(ctx, st.ID, state.Event{Name: model.EventDeadlinePassed})
		if err != nil {
			return progressed, err
		}
		progressed = progressed || !out.Ignored
	}
	return progressed, nil
}

// holdDue is a requirement whose hold deadline has passed.
type holdDue struct{ id, hold string }

// wakeHolds sends deadline_passed (H12, H17, H18) to requirements whose hold
// deadline is due: a requirement-level rescuer that ran out of time, an owner
// ask that got no answer (one reminder) and a parked requirement (D-153).
func (s *Scheduler) wakeHolds(ctx context.Context) (bool, error) {
	now := s.d.Clock.Now()
	var due []holdDue
	err := s.d.DB.Read(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `SELECT id, hold, hold_deadline FROM requirements
			WHERE status = 'submitted' AND hold IN ('rescue', 'owner', 'parked') AND hold_deadline IS NOT NULL ORDER BY id`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var d holdDue
			var at string
			if err := rows.Scan(&d.id, &d.hold, &at); err != nil {
				return err
			}
			t, err := time.Parse(rw.TimeLayout, at)
			if err != nil {
				return err
			}
			if !now.Before(t) && s.serves(d.id) {
				due = append(due, d)
			}
		}
		return rows.Err()
	})
	if err != nil {
		return false, err
	}
	progressed := false
	for _, d := range due {
		ro, err := s.d.Engine.TransitionReq(ctx, s.d.DB, d.id, state.Event{Name: model.EventDeadlinePassed})
		if err != nil {
			return progressed, err
		}
		progressed = progressed || !ro.Ignored
	}
	return progressed, nil
}
