package sched

import (
	"context"
	"database/sql"
	"strings"

	"github.com/andrewrong/foreman/internal/resource/gate"
)

// Gate wait reasons (D-358): a merge step the Gate keeps waiting records why
// on its pending Run ("gate: code:resource"), so "foreman status" can say it.
// The note is rewritten only when the reason changes and cleared once the
// lease is granted.

const gateNotePrefix = "gate: "

// gateReason renders the reasons of a Wait as "code:resource, ...".
func gateReason(w *gate.Wait) string {
	if w == nil {
		return ""
	}
	parts := make([]string, 0, len(w.Reasons))
	for _, r := range w.Reasons {
		parts = append(parts, r.String())
	}
	if len(parts) == 0 {
		return w.Reason
	}
	return strings.Join(parts, ", ")
}

// rememberGate keeps the latest Wait reason of step (empty: none).
func (s *Scheduler) rememberGate(stepID, reason string) {
	s.obsMu.Lock()
	defer s.obsMu.Unlock()
	if s.gateWait == nil {
		s.gateWait = map[string]string{}
	}
	if reason == "" {
		delete(s.gateWait, stepID)
		return
	}
	s.gateWait[stepID] = reason
}

// recordGateWait writes the step's latest Gate reason on its Run, or clears a
// reason written earlier when the step has none now. Only a change touches the
// database or the log.
func (s *Scheduler) recordGateWait(ctx context.Context, stepID, runID string) error {
	s.obsMu.Lock()
	reason := s.gateWait[stepID]
	if s.gateNoted[runID] == reason {
		s.obsMu.Unlock()
		return nil
	}
	if s.gateNoted == nil {
		s.gateNoted = map[string]string{}
	}
	if reason == "" {
		delete(s.gateNoted, runID)
	} else {
		s.gateNoted[runID] = reason
	}
	s.obsMu.Unlock()
	s.noteCause("", stepID, "gate", reason)
	note := sql.NullString{String: gateNotePrefix + reason, Valid: reason != ""}
	return s.d.DB.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `UPDATE runs SET note = ? WHERE id = ? AND (note IS NULL OR note LIKE 'gate: %')`, note, runID)
		return err
	})
}
