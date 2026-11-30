package rows

import (
	"context"
	"database/sql"
	"time"

	"github.com/andrewrong/foreman/internal/store/sqlite"
)

// WakeQueued sends deadline_passed (S09) to queued steps that waited longer than
// the queued deadline: the step stays queued and the owner gets one alert
// (D-153). apply reports whether the event was ignored.
func WakeQueued(ctx context.Context, now time.Time, steps []Step, apply func(ctx context.Context, stepID string) (ignored bool, err error)) (bool, error) {
	progressed := false
	for _, st := range steps {
		if st.Deadline.IsZero() || now.Before(st.Deadline) {
			continue
		}
		ignored, err := apply(ctx, st.ID)
		if err != nil {
			return progressed, err
		}
		progressed = progressed || !ignored
	}
	return progressed, nil
}

type holdDue struct{ id, hold string }

// WakeHolds sends deadline_passed (H12, H17, H18) to requirements whose hold
// deadline is due: a requirement-level rescuer that ran out of time, an owner
// ask that got no answer (one reminder) and a parked requirement (D-153).
func WakeHolds(ctx context.Context, db *sqlite.DB, now time.Time, serves func(reqID string) bool, send func(ctx context.Context, reqID string) (ignored bool, err error)) (bool, error) {
	var due []holdDue
	err := db.Read(ctx, func(tx *sql.Tx) error {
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
			t, err := time.Parse(TimeLayout, at)
			if err != nil {
				return err
			}
			if !now.Before(t) && serves(d.id) {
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
		ignored, err := send(ctx, d.id)
		if err != nil {
			return progressed, err
		}
		progressed = progressed || !ignored
	}
	return progressed, nil
}
