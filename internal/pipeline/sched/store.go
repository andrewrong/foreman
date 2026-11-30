package sched

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"time"

	"github.com/andrewrong/foreman/internal/pipeline/state"
	"github.com/andrewrong/foreman/internal/spec/model"
)

// timeLayout is the fixed-width format internal/pipeline/state writes.
const timeLayout = "2006-01-02T15:04:05.000000000Z07:00"

// stepRow is the part of a step the scheduler reads. It never writes the
// state columns; only state.Transition does (C-01).
type stepRow struct {
	ID, ReqID, Type, Goal string
	Seq                   int
	State, Stage, Reason  string
	Acceptance, DependsOn []string
	Deadline              time.Time // zero when none
	LastReviewed          string
	FixFor                string // fix step: the integrate step it repairs
}

// reqRow is the part of a requirement the scheduler reads.
type reqRow struct {
	ID, Priority, Branch, Hold string
	SessionRepo                string
	Spec                       model.Spec
	BudgetTokens               int
	BudgetExtensions           int
}

// runRow is an E-RUN row.
type runRow struct {
	ID, Role, Status, Model string
}

const stepColumns = `id, req_id, seq, type, goal, state, stage, reason, acceptance, depends_on, deadline, last_reviewed_sha, fix_for`

func scanStepRow(sc interface{ Scan(...any) error }) (stepRow, error) {
	var s stepRow
	var reason, deadline, last, fixFor sql.NullString
	var acc, deps string
	if err := sc.Scan(&s.ID, &s.ReqID, &s.Seq, &s.Type, &s.Goal, &s.State, &s.Stage, &reason, &acc, &deps, &deadline, &last, &fixFor); err != nil {
		return s, err
	}
	s.Reason, s.LastReviewed, s.FixFor = reason.String, last.String, fixFor.String
	if deadline.Valid {
		t, err := time.Parse(timeLayout, deadline.String)
		if err != nil {
			return s, fmt.Errorf("sched: step %s deadline: %w", s.ID, err)
		}
		s.Deadline = t
	}
	if err := json.Unmarshal([]byte(acc), &s.Acceptance); err != nil {
		return s, err
	}
	return s, json.Unmarshal([]byte(deps), &s.DependsOn)
}

// stepsIn lists steps in the given state ordered by requirement priority,
// then requirement id and seq, so P0 work dispatches first.
func (s *Scheduler) stepsIn(ctx context.Context, state string) ([]stepRow, error) {
	var out []stepRow
	err := s.d.DB.Read(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `SELECT s.id, s.req_id, s.seq, s.type, s.goal, s.state, s.stage, s.reason, s.acceptance, s.depends_on, s.deadline, s.last_reviewed_sha, s.fix_for
			FROM steps s JOIN requirements r ON r.id = s.req_id
			WHERE s.state = ? AND r.status = 'submitted' ORDER BY r.priority, s.req_id, s.seq`, state)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			st, err := scanStepRow(rows)
			if err != nil {
				return err
			}
			if s.serves(st.ReqID) { // a requirement of a removed project file waits
				out = append(out, st)
			}
		}
		return rows.Err()
	})
	return out, err
}

func (s *Scheduler) loadReq(ctx context.Context, id string) (reqRow, error) {
	var r reqRow
	var spec string
	var session sql.NullString
	err := s.d.DB.Read(ctx, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, `SELECT id, priority, branch, hold, session_repo, spec, budget_tokens, budget_extensions
			FROM requirements WHERE id = ?`, id).Scan(&r.ID, &r.Priority, &r.Branch, &r.Hold, &session, &spec, &r.BudgetTokens, &r.BudgetExtensions)
	})
	if err != nil {
		return r, err
	}
	r.SessionRepo = session.String
	return r, json.Unmarshal([]byte(spec), &r.Spec)
}

func (s *Scheduler) loadStep(ctx context.Context, id string) (stepRow, error) {
	var st stepRow
	err := s.d.DB.Read(ctx, func(tx *sql.Tx) error {
		var err error
		st, err = scanStepRow(tx.QueryRowContext(ctx, `SELECT `+stepColumns+` FROM steps WHERE id = ?`, id))
		return err
	})
	return st, err
}

func (s *Scheduler) stepsOf(ctx context.Context, reqID string) ([]stepRow, error) {
	var out []stepRow
	err := s.d.DB.Read(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `SELECT `+stepColumns+` FROM steps WHERE req_id = ? ORDER BY seq`, reqID)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			st, err := scanStepRow(rows)
			if err != nil {
				return err
			}
			out = append(out, st)
		}
		return rows.Err()
	})
	return out, err
}

// depsDone reports whether every dependency of st is done (guard deps).
func depsDone(st stepRow, all []stepRow) bool {
	state := map[string]string{}
	for _, o := range all {
		state[o.ID] = o.State
	}
	for _, d := range st.DependsOn {
		if state[d] != "done" {
			return false
		}
	}
	return true
}

// fixOutcome is the exit event of an integrate step waiting for its fix step:
// fix_done once the newest fix step for it is done, fix_dropped if it was
// dropped, "" while it is still open.
func fixOutcome(integrate stepRow, all []stepRow) string {
	var newest *stepRow
	for i := range all {
		if all[i].FixFor == integrate.ID && (newest == nil || all[i].Seq > newest.Seq) {
			newest = &all[i]
		}
	}
	switch {
	case newest == nil:
		return ""
	case newest.State == "done":
		return "fix_done"
	case newest.State == "dropped":
		return "fix_dropped"
	}
	return ""
}

// singleStep computes the guard single_step: the requirement has exactly one
// work step, it is done, and there is no fix step (S29/S30).
func singleStep(all []stepRow) string {
	work, done := 0, 0
	for _, o := range all {
		if o.Type == "integrate" || o.State == "dropped" {
			continue
		}
		if o.Type == "fix" {
			return "many"
		}
		work++
		if o.State == "done" {
			done++
		}
	}
	if work == 1 && done == 1 {
		return "one"
	}
	return "many"
}

// overBudget is the guard budget (H4): cumulative usage above twice the
// requirement budget (budget 0 means unlimited), or cumulative model cost far
// above what the project's merged requirements cost (D-120 4). ask carries the
// cost reason for the second case.
func (s *Scheduler) overBudget(ctx context.Context, r reqRow) (over bool, ask *state.AskContent, err error) {
	if r.BudgetTokens > 0 {
		var used int64
		err := s.d.DB.Read(ctx, func(tx *sql.Tx) error {
			return tx.QueryRowContext(ctx, `SELECT `+usageTokensSQL+` FROM runs WHERE req_id = ?`, r.ID).Scan(&used)
		})
		if err != nil {
			return false, nil, err
		}
		if used > int64(r.BudgetTokens)*int64(1+r.BudgetExtensions)*2 {
			return true, nil, nil
		}
	}
	return s.overCost(ctx, r)
}

// budgetFailures is how many recent failures the H4 ask lists (D-138 3).
const budgetFailures = 3

// withFailures appends the requirement's most recent failures (signature and
// reason, newest first) to the H4 ask, so that the owner can tell a requirement
// that is big from one that spins on the same failure (D-138 3).
func (s *Scheduler) withFailures(ctx context.Context, r reqRow, ask *state.AskContent) (*state.AskContent, error) {
	var fails []state.FailureLine
	err := s.d.DB.Read(ctx, func(tx *sql.Tx) (err error) {
		fails, err = state.RequirementFailures(ctx, tx, r.ID)
		return err
	})
	if err != nil {
		return ask, err
	}
	if ask == nil {
		ask = &state.AskContent{HItem: "H4",
			What:    fmt.Sprintf("H4：需求 %s 累计用量超过预算上限的 2 倍", r.ID),
			Changes: "选择继续：该需求的预算放宽一份并继续派发；选择终止：放弃该需求",
			Checked: "用量取自各次运行记录的 token 之和"}
	}
	if len(fails) == 0 {
		ask.What += "\n最近没有检查失败记录，花费来自需求本身的工作量"
		return ask, nil
	}
	ask.What += "\n最近失败（新的在前）："
	for i := len(fails) - 1; i >= 0 && len(fails)-i <= budgetFailures; i-- {
		ask.What += fmt.Sprintf("\n- %s（步骤 %s）", fails[i].Signature, fails[i].StepID)
	}
	return ask, nil
}

// currentRun returns the newest Run of a step that has not ended.
func (s *Scheduler) currentRun(ctx context.Context, stepID string) (runRow, bool, error) {
	var r runRow
	var model sql.NullString
	err := s.d.DB.Read(ctx, func(tx *sql.Tx) error {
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

// lastCheckFailure returns the open kind=check finding of a step (ACR-01).
func (s *Scheduler) lastCheckFailure(ctx context.Context, stepID string) (tests []string, tail string, ok bool, err error) {
	var ft, lt string
	err = s.d.DB.Read(ctx, func(tx *sql.Tx) error {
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

// priorAttempts returns the last two ended coder Runs of the step, newest
// first (D-111). Run ids are r<base36 seq>, so length then text orders them.
func (s *Scheduler) priorAttempts(ctx context.Context, stepID string) (out []Attempt, err error) {
	err = s.d.DB.Read(ctx, func(tx *sql.Tx) error {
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

// openReviewFindings returns the step's open kind=review findings, oldest first.
func (s *Scheduler) openReviewFindings(ctx context.Context, stepID string) ([]FindingLine, error) {
	var out []FindingLine
	err := s.d.DB.Read(ctx, func(tx *sql.Tx) error {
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
