package sched

import "strings"

// Wait causes (D-186): why a step sits queued, or why a Run went back to
// pending, logged only when the cause changes, so "foreman runs time" can name
// a wait the step table does not.

// noteCause records that kind ("queue" or "pause") of step now has cause and
// logs the change; an empty cause ends the wait and is logged only if one was
// open. reqID may be empty; it is then the prefix of the step id.
func (s *Scheduler) noteCause(reqID, stepID, kind, cause string) {
	if s.d.Log == nil {
		return
	}
	if reqID == "" {
		reqID, _, _ = strings.Cut(stepID, "/")
	}
	key := kind + " " + stepID
	s.obsMu.Lock()
	if s.causes[key] == cause {
		s.obsMu.Unlock()
		return
	}
	if s.causes == nil {
		s.causes = map[string]string{}
	}
	if cause == "" {
		delete(s.causes, key)
	} else {
		s.causes[key] = cause
	}
	s.obsMu.Unlock()
	s.d.Log.Info("wait cause "+stepID+" "+kind+": "+cause, "project", s.nameOf(reqID), "req", reqID,
		"step", stepID, "event", "wait_cause", "kind", kind, "cause", cause)
}

// queueCause says why a queued step is not dispatched this Tick.
func (s *Scheduler) queueCause(req reqRow, st stepRow) string {
	switch {
	case !s.opens(req.ID):
		return "not-served"
	case st.Type != "integrate" && s.halted() && (st.Stage == "code" || st.Stage == "review" || st.Stage == "check"):
		return "halt" // drain or breaker (D-110)
	}
	return "health-gate" // D-104
}
