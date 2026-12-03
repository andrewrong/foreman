package state

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/pipeline/state/decide"
	"github.com/andrewrong/foreman/internal/spec/model"
	"github.com/andrewrong/foreman/internal/store/sqlite"
)

// ErrLegacyFlow: the legacy requirement flow was removed; a requirement that
// asks for it, by its own flow or by the configured default, is refused (D-260).
var ErrLegacyFlow = errors.New("state: the legacy requirement flow was removed; requirements run the blueprint flow only")

// InsertDraft stores a draft; the flow is fixed here (D-233).
func (e *Engine) InsertDraft(ctx context.Context, db *sqlite.DB, r model.Requirement) error {
	if r.Flow == "" {
		r.Flow = model.Flow(e.cfg.DefaultFlow)
	}
	if r.Flow == model.FlowLegacy {
		return ErrLegacyFlow
	}
	return InsertRequirement(ctx, db, r)
}

// InsertRequirement stores a new requirement with the initial hold/counters
// of r. This and InsertStep are the creation entry points of the rows
// Transition later changes (C-01: the state columns are written only here and
// in Transition). r must be valid (internal/spec/validate), except a draft; an
// id that is already a draft is overwritten (intake's save and submit).
func InsertRequirement(ctx context.Context, db *sqlite.DB, r model.Requirement) error {
	return db.Write(ctx, func(tx *sql.Tx) error { return insertRequirementTx(ctx, tx, r) })
}

// SubmitRequirement is the owner's submit (D-092, ACR-14) in ONE transaction:
// it stores r (status submitted) with its steps; when there are no steps
// (a direct caller; intake gives every size one step, D-220) it then fires
// replan_trigger on the requirement, so table B row H01 sets hold=replan and
// records the planner Run (create_run_when_drained). Either everything exists afterwards or nothing
// does. The steps' ReqID is set to r.ID; a dependency must name its full step id.
func (e *Engine) SubmitRequirement(ctx context.Context, db *sqlite.DB, r model.Requirement, steps []model.Step) error {
	var c *txc
	if r.Flow == model.FlowLegacy || (r.Flow == "" && e.cfg.DefaultFlow == string(model.FlowLegacy)) {
		return ErrLegacyFlow
	}
	err := db.Write(ctx, func(tx *sql.Tx) error {
		stored := e.cfg.DefaultFlow // Scan leaves it when no row exists
		if r.Flow != "" {
			stored = string(r.Flow)
		}
		if qerr := tx.QueryRowContext(ctx, `SELECT flow FROM requirements WHERE id = ?`, r.ID).Scan(&stored); qerr != nil && !errors.Is(qerr, sql.ErrNoRows) {
			return qerr
		}
		r.Flow = model.Flow(stored)
		if r.Flow == model.FlowBlueprint {
			steps = nil // no steps, no planner (D-233)
		}
		if len(steps) == 0 {
			r.Hold = model.HoldNone
		}
		if err := insertRequirementTx(ctx, tx, r); err != nil {
			return err
		}
		for _, s := range steps {
			s.ReqID = r.ID
			if err := insertStepTx(ctx, tx, e.clk, s); err != nil {
				return err
			}
		}
		if r.Flow == model.FlowBlueprint || len(steps) > 0 || len(r.After) > 0 {
			return nil // with prerequisites the planner starts once they are merged (D-188, sched)
		}
		c = e.newTxc(ctx, tx, Event{Name: "replan_trigger", Detail: "submitted by the owner without steps (" + string(r.Size) + ")"})
		_, err := c.transitionReq(r.ID)
		return err
	})
	if err == nil {
		e.logAccepted(r, len(steps))
		e.emit(c)
	}
	return err
}

func insertRequirementTx(ctx context.Context, tx *sql.Tx, r model.Requirement) error {
	hold := string(r.Hold)
	if hold == "" {
		hold = HoldNone
	}
	status := string(r.Status)
	if status == "" {
		status = string(model.StatusDraft)
	}
	parked := 0
	if r.Parked {
		parked = 1
	}
	res, err := tx.ExecContext(ctx, `INSERT INTO requirements (id, kind, source, priority, spec_version, spec,
		branch, parked, hold, req_counters, last_l0_sha, session_repo, base_fix_sha, status, size,
		budget_tokens, budget_quota_pct, after, flow)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (id) DO UPDATE SET spec = excluded.spec, size = excluded.size, status = excluded.status,
		hold = excluded.hold, after = excluded.after WHERE requirements.status = 'draft'`,
		r.ID, r.Kind, r.Source, r.Priority, r.SpecVersion, jsonText(r.Spec), r.Branch, parked, hold,
		jsonText(r.ReqCounters), nullStr(r.LastL0SHA), nullStr(r.SessionRepo), nil, status, r.Size,
		r.Budget.Tokens, r.Budget.QuotaPct, jsonText(orEmpty(r.After)), flowOf(r))
	if err != nil {
		return err
	}
	if n, aerr := res.RowsAffected(); aerr == nil && n == 0 {
		err = fmt.Errorf("requirement %s exists and is not a draft", r.ID)
	}
	return err
}

// StartIntakeRun inserts the pending intake Run of draft reqID (D-098 ②); a
// non-empty runModel replaces the configured model. It returns the Run's id.
func (e *Engine) StartIntakeRun(ctx context.Context, db *sqlite.DB, reqID, runModel string) (id string, err error) {
	err = db.Write(ctx, func(tx *sql.Tx) error {
		c := e.newTxc(ctx, tx, Event{})
		if c.req, err = loadReq(ctx, tx, reqID); err != nil {
			return err
		}
		if id, err = c.createRun("intake", nil); err == nil {
			_, err = tx.ExecContext(ctx, `UPDATE runs SET model = COALESCE(NULLIF(?, ''), model) WHERE id = ?`, runModel, id)
		}
		return err
	})
	return id, err
}

// InsertStep stores a new step. A zero State means queued at the first stage
// of its type with the queued deadline of clk (nil = real clock). The step's
// seq is the next free number of its requirement.
func InsertStep(ctx context.Context, db *sqlite.DB, clk clock.Clock, s model.Step) error {
	if clk == nil {
		clk = clock.Real()
	}
	return db.Write(ctx, func(tx *sql.Tx) error { return insertStepTx(ctx, tx, clk, s) })
}

func insertStepTx(ctx context.Context, tx *sql.Tx, clk clock.Clock, s model.Step) error {
	state, stage := string(s.State), string(s.Stage)
	if state == "" {
		state = "queued"
	}
	if stage == "" {
		stage = firstStageOf(string(s.Type))
	}
	role := string(s.CodeRole)
	if role == "" {
		role = "coder"
	}
	var seq int
	if err := tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(seq), 0) + 1 FROM steps WHERE req_id = ?`, s.ReqID).Scan(&seq); err != nil {
		return err
	}
	id := s.ID
	if id == "" {
		id = fmt.Sprintf("%s/S%d", s.ReqID, seq)
	}
	var deadline, queuedAt any
	if state == "queued" {
		deadline = fmtTime(clk.Now().Add(decide.DefaultQueued))
		queuedAt = fmtTime(clk.Now())
	}
	counters := map[string]int(s.Counters)
	if counters == nil {
		counters = map[string]int{}
	}
	_, err := tx.ExecContext(ctx, `INSERT INTO steps (id, req_id, seq, type, code_role, goal, acceptance,
		depends_on, touches, state, stage, resume_stage, reason, deadline, counters, commit_sha, queued_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		id, s.ReqID, seq, s.Type, role, s.Goal, jsonText(nonNil(s.Acceptance)), jsonText(nonNil(s.DependsOn)),
		jsonText(nonNil(s.Touches)), state, stage, nullStr(string(s.ResumeStage)), nullStr(s.Reason),
		deadline, jsonText(counters), nullStr(s.Commit), queuedAt)
	return err
}

// flowOf is the flow a requirement is created with; an unset flow is legacy.
func flowOf(r model.Requirement) string {
	if r.Flow == model.FlowBlueprint {
		return string(model.FlowBlueprint)
	}
	return string(model.FlowLegacy)
}
