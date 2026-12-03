package state

import (
	"log/slog"

	"github.com/andrewrong/foreman/internal/spec/model"
)

// Timeline records (D-186): the requirement-level facts that "foreman runs
// time" cannot get from the tables. They are logged after the write
// transaction committed, never from inside it, so a rolled-back transaction
// leaves no record.

// SetLog sets the structured logger of the Engine; nil (the default) logs nothing.
func (e *Engine) SetLog(l *slog.Logger) { e.log = l }

// logAccepted logs that a requirement was accepted (stored) by the owner's
// submit, the inbox and the intake alike: all of them come through
// SubmitRequirement.
func (e *Engine) logAccepted(r model.Requirement, steps int) {
	if e.log != nil {
		e.log.Info("requirement accepted: "+r.ID, "req", r.ID, "event", "req_accepted",
			"size", string(r.Size), "source", r.Source, "steps", steps)
	}
}

func cutText(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n]
}
