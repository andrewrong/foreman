package state

import (
	"slices"
	"strings"
)

// DeterministicPrefix starts the error signature of a handler error that will fail the same way
// every time (a 4xx the request caused, a non-network error); it is counted across Runs (D-193).
const DeterministicPrefix = "det:"

// resultEvents are the events that report the result of a Run; the counter
// resets declared as any_valid_result and any_non_infra_result fire on them
// (state-machine.yaml counters; smcheck uses the same list).
func resultEvents() []string {
	return []string{"run_ok", "check_pass", "check_fail", "review_approve", "review_changes",
		"merge_back_conflict", "merged", "merge_conflict", "spec_conflict", "bad_result", "budget_exceeded",
		"access_request", "l1_pass", "l1_fail", "foreman_defect"}
}

// autoResetCounters applies the "reset on result" rules of the step counters:
// bad_result resets on any valid result (not on bad_result itself) and infra
// on any result that is not infra. It runs before the row's effects, so an
// inc: of the same row is not undone.
func (c *txc) autoResetCounters() {
	if c.step == nil {
		return
	}
	if n := c.ev.Name; slices.Contains(resultEvents(), n) || n == "ci_progress" || n == "lease_wait" {
		c.step.counters["tick_errors"], c.step.counters["det_errors"], c.step.lastError = 0, 0, "" // the handler worked (D-151, D-193)
	}
	if !slices.Contains(resultEvents(), c.ev.Name) {
		return
	}
	if c.ev.Name != "bad_result" {
		c.step.counters["bad_result"] = 0
	}
	c.step.counters["infra"] = 0
}

// closeOnL1Pass is the implicit write of l1_pass (state-machine.yaml
// implicit_writes, D-073 applied to L1): the integrate step's open check
// findings, written by an earlier l1_fail, are closed when L1 passes again.
func (c *txc) closeOnL1Pass() error {
	if c.step == nil || c.step.typ != "integrate" || c.ev.Name != "l1_pass" {
		return nil
	}
	return c.closeFindings("check")
}

// trackError keeps the persisted repeat count of handler errors (D-151): a
// tick_error with another signature than the last starts the count over, and
// tick_ok (the handler worked this Tick) clears it. Both are written even
// though tick_ok is an ignored event.
func (c *txc) trackError() error {
	s, ev := c.step, c.ev
	switch {
	case ev.Name == "tick_ok" && (s.lastError != "" || s.counters["tick_errors"] > 0 || s.counters["det_errors"] > 0):
		s.counters["tick_errors"], s.counters["det_errors"], s.lastError = 0, 0, ""
	case ev.Name == "tick_error":
		if s.lastError != ev.ErrSig {
			s.counters["tick_errors"], s.counters["det_errors"], s.lastError = 0, 0, ev.ErrSig
		}
		// det_errors counts the same deterministic error across Runs and restarts (D-193): the rows
		// S91/S94 and S93b/S96b increment it; the infra backoff (S92) does not clear it and a
		// transient signature never counts.
		if !strings.HasPrefix(ev.ErrSig, DeterministicPrefix) {
			s.counters["det_errors"] = 0
		}
	default:
		return nil
	}
	return c.saveStep(s)
}
