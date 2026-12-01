package rows

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"sort"

	"github.com/andrewrong/foreman/internal/spec/model"
)

// Reader is the read side of work.db (sqlite.DB satisfies it).
type Reader interface {
	Read(ctx context.Context, fn func(tx *sql.Tx) error) error
}

// StepsIn lists steps in the given state ordered by requirement id and seq;
// the dispatch order (effective priority first, D-189) is the scheduler's.
func StepsIn(ctx context.Context, db Reader, state string, serves func(reqID string) bool) ([]Step, error) {
	var out []Step
	err := db.Read(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `SELECT s.id, s.req_id, s.seq, s.type, s.goal, s.state, s.stage, s.reason, s.acceptance, s.depends_on, s.deadline, s.last_reviewed_sha, s.fix_for, s.counters, s.queued_at, EXISTS (SELECT 1 FROM runs WHERE runs.step_id = s.id)
			FROM steps s JOIN requirements r ON r.id = s.req_id
			WHERE s.state = ? AND r.status = 'submitted' ORDER BY s.req_id, s.seq`, state)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			st, err := ScanStep(rows)
			if err != nil {
				return err
			}
			if serves == nil || serves(st.ReqID) { // a requirement of a removed project file waits
				out = append(out, st)
			}
		}
		return rows.Err()
	})
	return out, err
}

func LoadReq(ctx context.Context, db Reader, id string) (Req, error) {
	var r Req
	var spec string
	var session sql.NullString
	err := db.Read(ctx, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, `SELECT id, priority, branch, hold, session_repo, session_repo_state, spec, budget_tokens, budget_extensions
			FROM requirements WHERE id = ?`, id).Scan(&r.ID, &r.Priority, &r.Branch, &r.Hold, &session, &r.SessionRepoState, &spec, &r.BudgetTokens, &r.BudgetExtensions)
	})
	if err != nil {
		return r, err
	}
	r.SessionRepo = session.String
	return r, json.Unmarshal([]byte(spec), &r.Spec)
}

func LoadStep(ctx context.Context, db Reader, id string) (Step, error) {
	var st Step
	err := db.Read(ctx, func(tx *sql.Tx) error {
		var err error
		st, err = ScanStep(tx.QueryRowContext(ctx, `SELECT `+StepColumns+` FROM steps WHERE id = ?`, id))
		return err
	})
	return st, err
}

func StepsOf(ctx context.Context, db Reader, reqID string) ([]Step, error) {
	var out []Step
	err := db.Read(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `SELECT `+StepColumns+` FROM steps WHERE req_id = ? ORDER BY seq`, reqID)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			st, err := ScanStep(rows)
			if err != nil {
				return err
			}
			out = append(out, st)
		}
		return rows.Err()
	})
	return out, err
}

// CurrentRun returns the newest Run of a step that has not ended.
func CurrentRun(ctx context.Context, db Reader, stepID string) (Run, bool, error) {
	var r Run
	var model sql.NullString
	err := db.Read(ctx, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, `SELECT id, role, status, model FROM runs
			WHERE step_id = ? AND status IN ('pending', 'running') ORDER BY started_at DESC, id DESC LIMIT 1`, stepID).
			Scan(&r.ID, &r.Role, &r.Status, &model)
	})
	r.Model = model.String
	if err == sql.ErrNoRows {
		return r, false, nil
	}
	return r, err == nil, err
}

// LastCheckFailure returns the open kind=check finding of a step (ACR-01).
func LastCheckFailure(ctx context.Context, db Reader, stepID string) (tests []string, tail string, ok bool, err error) {
	var ft, lt string
	err = db.Read(ctx, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, `SELECT failing_tests, log_tail FROM findings
			WHERE scope = ? AND kind = 'check' AND status = 'open' ORDER BY CAST(SUBSTR(id, 2) AS INTEGER) DESC LIMIT 1`, stepID).Scan(&ft, &lt)
	})
	if err == sql.ErrNoRows {
		return nil, "", false, nil
	}
	if err != nil {
		return nil, "", false, err
	}
	if err := json.Unmarshal([]byte(ft), &tests); err != nil {
		return nil, "", false, err
	}
	return tests, lt, true, nil
}

// PriorAttempts returns the last two ended coder Runs of the step, newest
// first (D-111). Run ids are r<base36 seq>, so length then text orders them.
func PriorAttempts(ctx context.Context, db Reader, stepID string) (out []Attempt, err error) {
	err = db.Read(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `SELECT COALESCE(outcome, ''), COALESCE(note, '') FROM runs
			WHERE step_id = ? AND role = 'coder' AND status = 'ended'
			ORDER BY LENGTH(id) DESC, id DESC LIMIT 2`, stepID)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var a Attempt
			if err := rows.Scan(&a.Outcome, &a.Note); err != nil {
				return err
			}
			out = append(out, a)
		}
		return rows.Err()
	})
	return out, err
}

// OpenReviewFindings returns the step's open kind=review findings, oldest first.
func OpenReviewFindings(ctx context.Context, db Reader, stepID string) ([]FindingLine, error) {
	var out []FindingLine
	err := db.Read(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `SELECT id, severity, location, problem, close_when FROM findings
			WHERE scope = ? AND kind = 'review' AND status = 'open' ORDER BY CAST(SUBSTR(id, 2) AS INTEGER)`, stepID)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var f FindingLine
			var loc sql.NullString
			if err := rows.Scan(&f.ID, &f.Severity, &loc, &f.Problem, &f.CloseWhen); err != nil {
				return err
			}
			var l struct {
				Path string `json:"path"`
				Line int    `json:"line"`
			}
			_ = json.Unmarshal([]byte(loc.String), &l)
			f.Location = fmt.Sprintf("%s:%d", l.Path, l.Line)
			out = append(out, f)
		}
		return rows.Err()
	})
	return out, err
}

// MergedCosts returns the cumulative cost (runCostSQL, summed per requirement) of the project's last limit
// merged requirements (all pull requests merged), newest first, skipping the
// requirement being judged.
func MergedCosts(ctx context.Context, db Reader, reqID, runCostSQL string, limit int) ([]float64, error) {
	project := model.ProjectOf(reqID)
	var out []float64
	err := db.Read(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `SELECT r.id, (SELECT `+runCostSQL+` FROM runs WHERE req_id = r.id)
			FROM requirements r
			WHERE r.id <> ? AND EXISTS (SELECT 1 FROM pull_requests p WHERE p.req_id = r.id)
			AND NOT EXISTS (SELECT 1 FROM pull_requests p WHERE p.req_id = r.id AND p.state <> 'merged')
			ORDER BY (SELECT MAX(u.ended_at) FROM runs u WHERE u.req_id = r.id) DESC, r.id DESC`, reqID)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() && len(out) < limit {
			var id string
			var cost float64
			if err := rows.Scan(&id, &cost); err != nil {
				return err
			}
			if model.ProjectOf(id) == project {
				out = append(out, cost)
			}
		}
		return rows.Err()
	})
	return out, err
}

// Median is the median of v (v is not modified).
func Median(v []float64) float64 {
	v = append([]float64(nil), v...)
	sort.Float64s(v)
	if m := len(v) / 2; len(v)%2 == 1 {
		return v[m]
	}
	return (v[len(v)/2-1] + v[len(v)/2]) / 2
}
