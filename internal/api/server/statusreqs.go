package server

// The requirements of the status document and their steps, read from work.db.

import (
	"context"
	"database/sql"

	"github.com/andrewrong/foreman/internal/pipeline/bpapply"
	"github.com/andrewrong/foreman/internal/spec/model"
	"github.com/andrewrong/foreman/internal/spec/validate"
)

// reqScope picks which requirements loadReqs returns.
type reqScope int

const (
	scopeActive   reqScope = iota // the in-flight ones status lists
	scopeFinished                 // done, dropped or reporting ones, newest first
	scopeOne                      // exactly one id, whatever its phase
)

func loadReqs(ctx context.Context, tx *sql.Tx) ([]Req, error) {
	return loadReqsScope(ctx, tx, scopeActive, "")
}

// reqRow is one requirements row with what DerivedPhase needs.
type reqRow struct {
	req     Req
	in      validate.PhaseInput
	legacy  bool // D-262: a historic row of the removed flow
	trackOK bool // D-125: the tracked branch carries its Req trailer
}

func queryReqRows(ctx context.Context, tx *sql.Tx, only string) ([]reqRow, error) {
	rows, err := tx.QueryContext(ctx, `SELECT r.id, COALESCE(json_extract(r.spec, '$.title'), ''), r.priority,
		r.status, r.dropped_reason IS NOT NULL AND r.dropped_reason <> '', r.parked, r.hold,
		EXISTS (SELECT 1 FROM pull_requests p WHERE p.req_id = r.id),
		NOT EXISTS (SELECT 1 FROM pull_requests p WHERE p.req_id = r.id AND p.state <> 'merged'),
		EXISTS (SELECT 1 FROM runs u WHERE u.req_id = r.id AND u.role = 'planner' AND u.status IN ('pending', 'running')),
		(SELECT MAX(started_at) FROM runs u WHERE u.req_id = r.id),
		EXISTS (SELECT 1 FROM tracked_done t WHERE t.req_id = r.id),
		(SELECT CASE WHEN u.outcome = 'bad_result' THEN u.note END FROM runs u
			WHERE u.req_id = r.id AND u.status = 'ended' ORDER BY u.ended_at DESC, u.id DESC LIMIT 1),
		(SELECT substr(u.note, 7) FROM runs u WHERE u.req_id = r.id AND u.status IN ('pending', 'running')
			AND u.note LIKE 'gate: %' ORDER BY u.started_at DESC, u.id DESC LIMIT 1),
		CASE WHEN r.flow = 'blueprint' THEN COALESCE(json_extract(r.bp, '$.state'), 'drafted') END, r.flow = 'legacy',
		COALESCE(json_extract(r.bp, '$.reason'), ''), COALESCE(json_extract(r.bp, '$.hold'), ''),
		COALESCE(json_extract(r.bp, '$.handoff_class'), ''), COALESCE(json_extract(r.bp, '$.fault'), ''), COALESCE(json_extract(r.bp, '$.wait_cause'), ''),
		COALESCE(json_extract(r.bp, '$.stuck.error'), ''), COALESCE(json_extract(r.bp, '$.stuck.count'), 0),
		COALESCE(r.dropped_reason, ''),
		(SELECT CASE WHEN u.outcome = 'bad_result' THEN u.ended_at END FROM runs u
			WHERE u.req_id = r.id AND u.status = 'ended' ORDER BY u.ended_at DESC, u.id DESC LIMIT 1),
		(SELECT MAX(ended_at) FROM runs u WHERE u.req_id = r.id),
		(SELECT p.number FROM pull_requests p WHERE p.req_id = r.id), COALESCE((SELECT p.state FROM pull_requests p WHERE p.req_id = r.id), '')
		FROM requirements r WHERE (? = '' OR r.id = ?) ORDER BY r.id`, only, only)
	if err != nil {
		return nil, err
	}
	var all []reqRow
	for rows.Next() {
		var x reqRow
		var status, hold string
		var parked bool
		var last, note, gateWait, bp, noteAt, ended sql.NullString
		var prNum sql.NullInt64
		var prState string
		if err := rows.Scan(&x.req.ID, &x.req.Title, &x.req.Priority, &status, &x.in.HasDroppedReason, &parked, &hold,
			&x.in.HasPR, &x.in.AllPRsMerged, &x.in.PlannerRunActive, &last, &x.trackOK, &note, &gateWait, &bp, &x.legacy,
			&x.req.BPReason, &x.req.BPHold, &x.req.HandoffClass, &x.req.Fault, &x.req.WaitCause, &x.req.Stuck, &x.req.StuckCount, &x.req.DroppedReason, &noteAt, &ended, &prNum, &prState); err != nil {
			_ = rows.Close()
			return nil, err
		}
		x.in.Status, x.in.Parked, x.in.Hold = model.ReqStatus(status), parked, model.Hold(hold)
		x.in.BPState = bp.String
		x.req.Hold, x.req.LastRun, x.req.Note = hold, parseTime(last), note.String
		x.req.GateWait = gateWait.String
		x.req.NoteAt, x.req.LastEnded = parseTime(noteAt), parseTime(ended)
		if prNum.Valid {
			x.req.PR = &PRRef{Number: int(prNum.Int64), State: prState}
		}
		all = append(all, x)
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return all, nil
}

// inScope reports whether a requirement in phase ph belongs to the scope.
func inScope(scope reqScope, ph model.Phase) bool {
	switch scope {
	case scopeOne:
		return true
	case scopeFinished:
		return ph == model.PhaseDone || ph == model.PhaseDropped || ph == model.PhaseReporting
	}
	return ph != model.PhaseDone && ph != model.PhaseDropped && ph != model.PhaseDraft && ph != model.PhaseReporting
}

// addPrereqs fills WaitFor and Gone from the requirement's prerequisites and
// records it as a waiter of each unsatisfied one.
func addPrereqs(ctx context.Context, tx *sql.Tx, req *Req, waiters map[string][]string) error {
	ps, err := bpapply.PrereqStates(ctx, tx, req.ID)
	if err != nil {
		return err
	}
	for _, p := range ps {
		switch {
		case p.Gone():
			req.Gone = append(req.Gone, p.ID)
		case !p.Satisfied():
			req.WaitFor = append(req.WaitFor, p.ID)
			waiters[p.ID] = append(waiters[p.ID], req.ID)
		}
	}
	return nil
}

func loadReqsScope(ctx context.Context, tx *sql.Tx, scope reqScope, only string) ([]Req, error) {
	all, err := queryReqRows(ctx, tx, only)
	if err != nil {
		return nil, err
	}
	out := []Req{}
	waiters := map[string][]string{} // prerequisite -> active requirements still waiting for its merge
	for _, x := range all {
		if x.trackOK && x.in.Status == model.StatusSubmitted && !x.in.HasDroppedReason {
			if scope == scopeActive {
				continue // done by trailer (D-125): phase done, not an active requirement
			}
			x.req.Phase = string(model.PhaseDone)
			out = append(out, x.req)
			continue
		}
		var steps []model.Step
		if !x.legacy { // D-262: a legacy row is shown as archived, its steps are not expanded
			var err error
			if steps, err = loadSteps(ctx, tx, x.req.ID); err != nil {
				return nil, err
			}
		}
		x.in.HasSteps, x.in.NonTerminalIntegrate, x.in.NonTerminalWork = validate.StepFlags(steps)
		// No feedback-report table exists yet, so ReportGenerated stays false:
		// a merged requirement reads "reporting" and is not listed as active.
		x.req.Phase = string(validate.DerivedPhase(x.in))
		if !inScope(scope, model.Phase(x.req.Phase)) {
			continue
		}
		if x.legacy {
			x.req.Phase = "legacy (archived)"
		}
		if cur := currentStep(steps); cur != nil {
			x.req.Step, x.req.State, x.req.Stage, x.req.Reason = cur.ID, string(cur.State), string(cur.Stage), cur.Reason
		}
		if x.req.BPReason == "ci_quota" { // D-684
			if x.req.CIQuotaSince, err = bpapply.QuotaWaitSince(ctx, tx, x.req.ID); err != nil {
				return nil, err
			}
		}
		if err := addPrereqs(ctx, tx, &x.req, waiters); err != nil {
			return nil, err
		}
		out = append(out, x.req)
	}
	for i := range out {
		out[i].WaitedBy = waiters[out[i].ID]
	}
	if err := fillChain(ctx, tx, out); err != nil {
		return nil, err
	}
	return out, nil
}

func loadSteps(ctx context.Context, tx *sql.Tx, reqID string) ([]model.Step, error) {
	rows, err := tx.QueryContext(ctx, `SELECT id, type, state, stage, COALESCE(reason, '') FROM steps WHERE req_id = ? ORDER BY seq`, reqID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var steps []model.Step
	for rows.Next() {
		var s model.Step
		var typ, st, stage string
		if err := rows.Scan(&s.ID, &typ, &st, &stage, &s.Reason); err != nil {
			return nil, err
		}
		s.Type, s.State, s.Stage = model.StepType(typ), model.StepState(st), model.Stage(stage)
		steps = append(steps, s)
	}
	return steps, rows.Err()
}

// currentStep is the running step if any, else the first non-terminal one.
func currentStep(steps []model.Step) *model.Step {
	var first *model.Step
	for i := range steps {
		s := &steps[i]
		if s.State == model.StateDone || s.State == model.StateDropped {
			continue
		}
		if s.State == model.StateRunning {
			return s
		}
		if first == nil {
			first = s
		}
	}
	return first
}
