package sched

import (
	"context"
	"database/sql"
	"fmt"
	"slices"

	"github.com/andrewrong/foreman/internal/pipeline/lifecycle"
	"github.com/andrewrong/foreman/internal/pipeline/state"
	"github.com/andrewrong/foreman/internal/spec/model"
)

// afterOpen is true when the requirement has no unmerged prerequisite (D-188).
// It feeds the deps guard of dispatch (a queued step of a blocked requirement
// goes to waiting(deps), S05) and the deps_done of wake (S10). A prerequisite
// that will never merge (dropped or missing) is raised with the owner once
// (H13); when the owner answered resume (hold is none again after the marker
// was written) the edge is removed and no longer counts.
func (s *Scheduler) afterOpen(ctx context.Context, req reqRow) (bool, error) {
	var ps []lifecycle.Prereq
	var edges []model.After
	err := s.d.DB.Read(ctx, func(tx *sql.Tx) (err error) {
		if ps, err = lifecycle.PrereqStates(ctx, tx, req.ID); err != nil {
			return err
		}
		edges, err = lifecycle.After(ctx, tx, req.ID)
		return err
	})
	if err != nil || len(ps) == 0 {
		return true, err
	}
	open := true
	for _, p := range ps {
		switch {
		case p.Satisfied():
		case p.Gone() && req.Hold == state.HoldNone:
			asked := false
			err := s.d.DB.Read(ctx, func(tx *sql.Tx) (err error) {
				asked, err = state.AfterWaived(ctx, tx, req.ID, p.ID, afterDroppedAsk(req.ID, p.ID).What)
				return
			})
			if err != nil {
				return false, err
			}
			if asked { // the owner resumed: stop waiting for it
				edges = slices.DeleteFunc(slices.Clone(edges), func(e model.After) bool { return e.Req == p.ID })
				if err := s.d.Engine.SetAfter(ctx, s.d.DB, req.ID, edges); err != nil {
					return false, err
				}
				continue
			}
			if _, err := s.d.Engine.RaiseAfterDropped(ctx, s.d.DB, req.ID, p.ID, afterDroppedAsk(req.ID, p.ID)); err != nil {
				return false, err
			}
			open = false
		default:
			open = false
		}
	}
	return open, nil
}

// afterDroppedAsk is the content of the H13 (owner_trigger) ask. HItem names the
// owner-ask item class (H5 is the generic "needs the owner" item that every
// owner_trigger ask defaults to), not the state-machine row.
func afterDroppedAsk(reqID, prereq string) *state.AskContent {
	return &state.AskContent{HItem: "H5",
		What:    fmt.Sprintf("需求 %s 要等 %s 合并，但 %s 已被放弃或不存在，永远不会合并", reqID, prereq, prereq),
		Changes: "回答之前 " + reqID + " 不会开始",
		Checked: "前置需求的状态",
		Options: []state.AskOption{
			{ID: "resume", Label: "不再等它，继续", Effect: "去掉对 " + prereq + " 的等待，" + reqID + " 照常开始"},
			{ID: "drop", Label: "终止本需求", Effect: "放弃 " + reqID}}}
}

// startDeferredPlans fires the replan trigger of submitted size m/l
// requirements whose prerequisites are all merged (D-188): with prerequisites
// the submit does not start the planner, so that the plan reads the new main.
// A requirement qualifies while it has no step, no hold and never had a planner
// Run. The same afterOpen raises a dropped prerequisite.
func (s *Scheduler) startDeferredPlans(ctx context.Context) (bool, error) {
	var ids []string
	err := s.d.DB.Read(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `SELECT id FROM requirements r WHERE status = 'submitted' AND hold = 'none' AND flow = 'legacy'
			AND COALESCE(dropped_reason, '') = '' AND pending_run = 'none'
			AND NOT EXISTS (SELECT 1 FROM steps WHERE req_id = r.id)
			AND NOT EXISTS (SELECT 1 FROM runs WHERE req_id = r.id AND role = 'planner') ORDER BY id`)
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
	progressed := false
	for _, id := range ids {
		if !s.serves(id) {
			continue
		}
		req, err := s.loadReq(ctx, id)
		if err != nil {
			return progressed, err
		}
		ok, err := s.afterOpen(ctx, req)
		if err != nil {
			return progressed, err
		}
		if !ok {
			continue
		}
		if _, err := s.d.Engine.TransitionReq(ctx, s.d.DB, id, state.Event{Name: "replan_trigger",
			Detail: "the prerequisites are merged (D-188)"}); err != nil {
			return progressed, err
		}
		progressed = true
	}
	return progressed, err
}

// afterGate is afterOpen for a requirement known by id.
func (s *Scheduler) afterGate(ctx context.Context, reqID string) (bool, error) {
	req, err := s.loadReq(ctx, reqID)
	if err != nil {
		return false, err
	}
	return s.afterOpen(ctx, req)
}
