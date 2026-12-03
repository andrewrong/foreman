package sched

import (
	"context"
	"database/sql"
	"log/slog"

	"github.com/andrewrong/foreman/internal/pipeline/lifecycle"
	"github.com/andrewrong/foreman/internal/pipeline/recover"
	"github.com/andrewrong/foreman/internal/pipeline/state"
	"github.com/andrewrong/foreman/internal/spec/model"
)

// Structured records (D-108). Every record carries project, req, step and run
// where they are known; Deps.Log nil makes all of this a no-op.

// runAttrs identify a Run in log records.
type runAttrs struct{ project, req, step, run string }

func (a runAttrs) args() []any {
	return []any{"project", a.project, "req", a.req, "step", a.step, "run", a.run}
}

// logRunStart notes a Run's attributes and logs its start the first time the
// reconciler sees it (later ticks, and a takeover after a restart, only
// refresh the attributes). A session Run still pending has not started: it is
// logged once its launch is confirmed (D-148, D-149).
func (s *Scheduler) logRunStart(run runRow, reqID, stepID string) {
	if s.d.Log == nil || (run.Status == "pending" && (run.Role == RoleCoder || run.Role == RoleReviewer)) {
		return
	}
	a := runAttrs{project: s.nameOf(reqID), req: reqID, step: stepID, run: run.ID}
	s.obsMu.Lock()
	if s.obs == nil {
		s.obs = map[string]runAttrs{}
	}
	_, seen := s.obs[run.ID]
	s.obs[run.ID] = a
	s.obsMu.Unlock()
	if !seen {
		s.d.Log.Info("run start: "+run.Role+" "+run.ID, append(a.args(), "role", run.Role, "model", run.Model)...)
	}
}

// logRunEnd logs the end of a Run with its outcome and the event's detail.
func (s *Scheduler) logRunEnd(runID string, ev model.Event) {
	if s.d.Log == nil {
		return
	}
	s.obsMu.Lock()
	a, ok := s.obs[runID]
	delete(s.obs, runID)
	s.obsMu.Unlock()
	if !ok {
		a = runAttrs{run: runID}
	}
	outcome := lifecycle.OutcomeOf(ev.Name)
	args := append(a.args(), "outcome", outcome, "event", ev.Name, "detail", ev.Detail)
	level := slog.LevelInfo
	if outcome != "ok" && outcome != "review_changes" { // D-257: the reviewer asking for changes is normal flow
		level = slog.LevelWarn
		if ev.Note != "" { // D-200: a failed session's output tail is in the log line too
			args = append(args, "note", recover.Redact(ev.Note))
		}
	}
	s.d.Log.Log(context.Background(), level, "run end: "+runID+" "+outcome, args...)
}

// logTransition logs an applied Transition of a step with the identity of its
// requirement and current Run.
func (s *Scheduler) logTransition(ctx context.Context, stepID string, ev state.Event, out state.Outcome) {
	if s.d.Log == nil || out.Ignored {
		return
	}
	a := runAttrs{step: stepID}
	_ = s.d.DB.Read(ctx, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, `SELECT req_id FROM steps WHERE id = ?`, stepID).Scan(&a.req)
	})
	a.project = s.nameOf(a.req)
	s.obsMu.Lock()
	for _, o := range s.obs {
		if o.step == stepID {
			a.run = o.run
		}
	}
	s.obsMu.Unlock()
	msg := stepID + " " + ev.Name + " -> " + out.To.State + "/" + out.To.Stage + " " + out.To.Reason
	s.d.Log.Info(msg, append(a.args(), "event", ev.Name, "state", out.To.State, "stage", out.To.Stage,
		"reason", out.To.Reason, "row", out.RowID, "detail", ev.Detail)...)
}
