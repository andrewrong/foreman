package rows

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
)

// Reader is the read side of work.db (sqlite.DB satisfies it).
type Reader interface {
	Read(ctx context.Context, fn func(tx *sql.Tx) error) error
}

func LoadReq(ctx context.Context, db Reader, id string) (Req, error) {
	var r Req
	var spec string
	var session, baseFix sql.NullString
	err := db.Read(ctx, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, `SELECT id, priority, branch, hold, session_repo, session_repo_state, spec, budget_tokens, budget_extensions, base_fix_sha
			FROM requirements WHERE id = ?`, id).Scan(&r.ID, &r.Priority, &r.Branch, &r.Hold, &session, &r.SessionRepoState, &spec, &r.BudgetTokens, &r.BudgetExtensions, &baseFix)
	})
	if err != nil {
		return r, err
	}
	r.SessionRepo, r.BaseFixSHA = session.String, baseFix.String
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
