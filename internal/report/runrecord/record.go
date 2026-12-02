// Package runrecord writes the run record of a finished requirement (D-194):
// per-step duration, retries, first-round CI result, manual interventions and
// cost, made by the program from work.db and never by a model. A cheap model
// only looks at anomalies (see notes.go) and only proposes.
package runrecord

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/store/sqlite"
)

const timeLayout = time.RFC3339

// Action kinds of the owner (owner_actions.kind).
const (
	ActionResume = "resume"
	ActionCancel = "cancel"
	ActionAnswer = "answer"
)

// ActionFor maps the option the owner chose for an ask to the kind of trace
// it leaves: resume and drop are the hold decisions, anything else an answer.
func ActionFor(option string) string {
	switch option {
	case "resume":
		return ActionResume
	case "drop":
		return ActionCancel
	}
	return ActionAnswer
}

// RecordAction leaves one trace of the owner's action on a requirement. It is
// called after the transition succeeded, so a refused command leaves nothing.
func RecordAction(ctx context.Context, db *sqlite.DB, clk clock.Clock, req, kind, detail string) error {
	return db.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO owner_actions (req_id, kind, detail, at) VALUES (?, ?, ?, ?)`,
			req, kind, detail, clk.Now().UTC().Format(timeLayout))
		return err
	})
}

// StepTime is the wall-clock span of the Runs of one step.
type StepTime struct {
	Step    string `json:"step"`
	Type    string `json:"type"`
	Seconds int64  `json:"seconds"`
	Runs    int    `json:"runs"`
}

// Record is one row of run_records.
type Record struct {
	Req           string
	Outcome       string // merged | dropped | cancelled
	FinishedAt    time.Time
	TotalSeconds  int64
	Retries       int
	FirstCI       string // pass | fail | none
	Interventions int
	CostUSD       float64
	Steps         []StepTime
}

// Recorder writes records and notes.
type Recorder struct {
	DB    *sqlite.DB
	Clock clock.Clock
	// Loc is the project time zone that decides the day of a note; nil is UTC.
	Loc *time.Location
	// Noter writes the proposals about anomalies; nil writes records only.
	Noter Noter
	Logf  func(format string, args ...any)

	nextNote time.Time // in memory: do not hammer a failing model
}

func (r *Recorder) loc() *time.Location {
	if r.Loc == nil {
		return time.UTC
	}
	return r.Loc
}

func (r *Recorder) logf(format string, args ...any) {
	if r.Logf != nil {
		r.Logf(format, args...)
	}
}

// Sweep writes the record of every submitted requirement that finished (its
// pull request merged, or it was dropped or cancelled) and has none yet, then
// lets the Noter look at the anomalies. Draft requirements are not recorded.
// It returns the number of records written.
func (r *Recorder) Sweep(ctx context.Context) (int, error) {
	var ids []string
	err := r.DB.Read(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `SELECT id FROM requirements q WHERE status = 'submitted'
			AND (dropped_reason IS NOT NULL OR EXISTS (SELECT 1 FROM pull_requests p WHERE p.req_id = q.id AND p.state = 'merged'))
			AND NOT EXISTS (SELECT 1 FROM run_records x WHERE x.req_id = q.id) ORDER BY id`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var id string
			if err := rows.Scan(&id); err != nil {
				return err
			}
			ids = append(ids, id)
		}
		return rows.Err()
	})
	if err != nil {
		return 0, fmt.Errorf("runrecord: find finished requirements: %w", err)
	}
	n := 0
	for _, id := range ids {
		if err := r.write(ctx, id); err != nil {
			return n, fmt.Errorf("runrecord: record %s: %w", id, err)
		}
		n++
	}
	if err := r.writeNotes(ctx); err != nil {
		return n, err
	}
	return n, nil
}

// write builds and stores the record of one requirement in one transaction.
func (r *Recorder) write(ctx context.Context, req string) error {
	return r.DB.Write(ctx, func(tx *sql.Tx) error {
		rec := Record{Req: req, FirstCI: "none", FinishedAt: r.Clock.Now()}
		var merged int
		var ci sql.NullString
		if err := tx.QueryRowContext(ctx, `SELECT COALESCE((SELECT state = 'merged' FROM pull_requests WHERE req_id = ?1), 0),
			(SELECT first_ci FROM pull_requests WHERE req_id = ?1),
			(SELECT COUNT(*) FROM owner_actions WHERE req_id = ?1),
			COALESCE((SELECT SUM(COALESCE(json_extract(usage, '$.cost_usd'), 0)) FROM runs WHERE req_id = ?1), 0)`, req).
			Scan(&merged, &ci, &rec.Interventions, &rec.CostUSD); err != nil {
			return err
		}
		var cancels int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM owner_actions WHERE req_id = ? AND kind = 'cancel'`, req).Scan(&cancels); err != nil {
			return err
		}
		switch {
		case merged == 1:
			rec.Outcome = "merged"
		case cancels > 0:
			rec.Outcome = "cancelled"
		default:
			rec.Outcome = "dropped"
		}
		if ci.Valid {
			rec.FirstCI = ci.String
		}
		if err := loadSteps(ctx, tx, &rec); err != nil {
			return err
		}
		steps, err := json.Marshal(rec.Steps)
		if err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO run_records
			(req_id, outcome, finished_at, total_seconds, retries, first_ci, interventions, cost_usd, steps)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`, rec.Req, rec.Outcome, rec.FinishedAt.UTC().Format(timeLayout),
			rec.TotalSeconds, rec.Retries, rec.FirstCI, rec.Interventions, rec.CostUSD, string(steps))
		return err
	})
}

// loadSteps fills the per-step spans, the total span and the retries: the
// coder and diagnoser Runs of a step beyond its first are retries.
func loadSteps(ctx context.Context, tx *sql.Tx, rec *Record) error {
	rows, err := tx.QueryContext(ctx, `SELECT COALESCE(r.step_id, ''), COALESCE(s.type, ''), r.role, r.started_at, r.ended_at
		FROM runs r LEFT JOIN steps s ON s.id = r.step_id WHERE r.req_id = ? ORDER BY r.started_at, r.id`, rec.Req)
	if err != nil {
		return err
	}
	defer rows.Close()
	type span struct {
		StepTime
		first, last time.Time
		work        int
	}
	var order []string
	by := map[string]*span{}
	var first, last time.Time
	for rows.Next() {
		var step, typ, role, start string
		var end sql.NullString
		if err := rows.Scan(&step, &typ, &role, &start, &end); err != nil {
			return err
		}
		st, err := time.Parse(timeLayout, start)
		if err != nil {
			return fmt.Errorf("run start %q: %w", start, err)
		}
		en := st
		if end.Valid {
			if en, err = time.Parse(timeLayout, end.String); err != nil {
				return fmt.Errorf("run end %q: %w", end.String, err)
			}
		}
		if first.IsZero() || st.Before(first) {
			first = st
		}
		if en.After(last) {
			last = en
		}
		if step == "" {
			continue
		}
		s := by[step]
		if s == nil {
			s = &span{StepTime: StepTime{Step: step, Type: typ}, first: st}
			by[step] = s
			order = append(order, step)
		}
		if en.After(s.last) {
			s.last = en
		}
		s.Runs++
		if role == "coder" || role == "diagnoser" {
			s.work++
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for _, id := range order {
		s := by[id]
		s.Seconds = int64(s.last.Sub(s.first).Seconds())
		rec.Steps = append(rec.Steps, s.StepTime)
		if s.work > 1 {
			rec.Retries += s.work - 1
		}
	}
	rec.TotalSeconds = int64(last.Sub(first).Seconds())
	return nil
}
