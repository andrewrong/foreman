package blueprint

import (
	"fmt"
	"slices"
	"strings"
)

func allStates() []string {
	return []string{Drafted, Queued, Coding, Checking, Reviewing, CIWait, Merging, Waiting,
		HoldTurns, HoldCost, HoldReview, HoldEnv, HoldGuardrail, HoldPrivacy, HandedOff, Done, Dropped, Rejected}
}

func isTerminal(state string) bool { return slices.Contains([]string{Done, Dropped, Rejected}, state) }

func hasPrefixEffect(effects []string, prefix string) bool {
	return slices.ContainsFunc(effects, func(e string) bool { return strings.HasPrefix(e, prefix) })
}

func violation(id, f string, a ...any) error { return fmt.Errorf("%s: %s", id, fmt.Sprintf(f, a...)) }

// CheckInvariants verifies inv1..inv13 (state-machine.yaml blueprint.invariants)
// for one applied transition. The first violated invariant, in order, is
// returned; its error text starts with its id.
func CheckInvariants(prev Machine, out Outcome) error {
	checks := []func(Machine, Outcome) error{inv1, inv2, inv3, inv4, inv5, inv6, inv7, inv8, inv9, inv10, inv11, inv12, inv13}
	for _, c := range checks {
		if err := c(prev, out); err != nil {
			return err
		}
	}
	return nil
}

// inv1: repair rounds and every counter stay within their caps.
func inv1(prev Machine, out Outcome) error {
	m := out.Machine
	if m.RepairRounds > RepairCap || (m.RepairRounds < prev.RepairRounds && out.RowID != "B101" && out.RowID != "B106" && out.RowID != "B117" && out.RowID != "B121") {
		return violation("inv1", "repair_rounds %d (was %d)", m.RepairRounds, prev.RepairRounds)
	}
	for name, v := range m.Counters {
		if c := Cap(name); c > 0 && v > c {
			return violation("inv1", "counter %s=%d over cap %d", name, v, c)
		}
	}
	return nil
}

// inv2: one branch per requirement, never replaced.
func inv2(prev Machine, out Outcome) error {
	m := out.Machine
	if prev.Branch != "" && m.Branch != prev.Branch {
		return violation("inv2", "branch changed from %q to %q", prev.Branch, m.Branch)
	}
	if m.Branch == "" && out.To != Rejected {
		return violation("inv2", "no branch in state %s", out.To)
	}
	return nil
}

// inv3: one coder session at a time; repair round 1 resumes, round 2 is fresh.
func inv3(_ Machine, out Outcome) error {
	m := out.Machine
	if m.State != Coding && m.Active != "" {
		return violation("inv3", "active session %q outside coding", m.Active)
	}
	seen := map[string]bool{}
	for _, s := range m.SessionIDs {
		if seen[s] {
			return violation("inv3", "session id %q used twice", s)
		}
		seen[s] = true
	}
	if m.State == Coding && !slices.Contains(m.SessionIDs, m.Active) {
		return violation("inv3", "active session %q is not a known session", m.Active)
	}
	if out.Mode == "repair" && (len(m.SessionIDs) < 2 || out.Session != m.SessionIDs[len(m.SessionIDs)-1]) {
		return violation("inv3", "a repair round must start a new session, got %q", out.Session)
	}
	return nil
}

// inv4: nothing starts on the way into a final or handoff state; a handed-off
// requirement leaves only through its own rows (reminders, continue, drop).
func inv4(prev Machine, out Outcome) error {
	if slices.Contains([]string{HandedOff, Done, Dropped, Rejected}, out.To) &&
		(hasPrefixEffect(out.Effects, "create_run:") || slices.Contains(out.Effects, "start_check")) {
		return violation("inv4", "work started on the way into %s: %v", out.To, out.Effects)
	}
	if prev.State == HandedOff && !slices.Contains([]string{"B08", "B95", "B96", "B97", "B99", "B101", "B102", "B106", "B111", "B112", "B121", "B131", "B135"}, out.RowID) {
		return violation("inv4", "row %s ran in handed_off", out.RowID)
	}
	return nil
}

// inv5: declared states; terminal states are final.
func inv5(prev Machine, out Outcome) error {
	if !slices.Contains(allStates(), out.Machine.State) {
		return violation("inv5", "undeclared state %q", out.Machine.State)
	}
	if out.To != out.Machine.State {
		return violation("inv5", "outcome state %s differs from machine state %s", out.To, out.Machine.State)
	}
	if isTerminal(prev.State) {
		return violation("inv5", "left terminal state %s", prev.State)
	}
	return nil
}

// inv6: stages are passed in order; done only with nothing left to pass.
func inv6(prev Machine, out Outcome) error {
	if out.To == Done && len(prev.Pending) > 0 {
		return violation("inv6", "done with stages left: %v", prev.Pending)
	}
	if len(prev.Pending) == 0 {
		return nil
	}
	order := stageOrder()
	if i := slices.Index(order, out.To); i > slices.Index(order, prev.Pending[0]) {
		return violation("inv6", "jumped to %s past %s", out.To, prev.Pending[0])
	}
	if out.To == prev.Pending[0] && prev.State != out.To && len(out.Machine.Pending) > 0 && out.Machine.Pending[0] == out.To {
		return violation("inv6", "stage %s entered but not popped", out.To)
	}
	return nil
}

// inv7: turns only grow; hold_turns needs the ceiling reached; ceiling >= 100.
func inv7(prev Machine, out Outcome) error {
	m := out.Machine
	if m.Turns < prev.Turns {
		return violation("inv7", "turns went down from %d to %d", prev.Turns, m.Turns)
	}
	if out.To == HoldTurns && prev.State != HoldTurns && m.Turns < m.TurnCeiling {
		return violation("inv7", "hold_turns at %d turns, ceiling %d", m.Turns, m.TurnCeiling)
	}
	if m.TurnCeiling < BudgetOf(0).Turns || m.TurnCeiling < prev.TurnCeiling {
		return violation("inv7", "turn ceiling %d (was %d)", m.TurnCeiling, prev.TurnCeiling)
	}
	return nil
}

// inv8: the cost cap is checked before a session starts and only grows.
func inv8(prev Machine, out Outcome) error {
	m := out.Machine
	total := m.CostTotal()
	creates := hasPrefixEffect(out.Effects, "create_run:")
	if out.To == HoldCost && prev.State != HoldCost &&
		(!slices.Contains([]string{Queued, Checking, Reviewing, HoldReview}, prev.State) || total <= m.CostCap || creates) {
		return violation("inv8", "hold_cost from %s at %.2f of %.2f (create_run %v)", prev.State, total, m.CostCap, creates)
	}
	if m.CostCap < prev.CostCap && out.RowID != "B117" { // D-593: a new part starts a new budget
		return violation("inv8", "cost cap lowered from %.2f to %.2f", prev.CostCap, m.CostCap)
	}
	if m.CostCap != prev.CostCap && m.CostCap <= total && out.RowID != "B117" {
		return violation("inv8", "cost cap %.2f raised to no more than the spend %.2f", m.CostCap, total)
	}
	for _, e := range out.Effects {
		if (strings.HasPrefix(e, "create_run:coder") || strings.HasPrefix(e, "create_run:reviewer")) && total > m.CostCap {
			return violation("inv8", "%s while the spend %.2f is over the cap %.2f", e, total, m.CostCap)
		}
	}
	return nil
}

// inv9: only the blueprint roles (coder, reviewer, ci_watch, merge) run.
func inv9(_ Machine, out Outcome) error {
	forbidden := []string{"planner", "rescuer", "replan", "fix_step", "integrate", "upgrade", "rereview"}
	for _, e := range out.Effects {
		if role, ok := strings.CutPrefix(e, "create_run:"); ok {
			role, _, _ = strings.Cut(role, "(")
			if !slices.Contains([]string{"coder", "reviewer", "ci_watch", "merge"}, role) {
				return violation("inv9", "role %q is not a blueprint role", role)
			}
		}
		if slices.ContainsFunc(forbidden, func(b string) bool { return strings.Contains(e, b) }) {
			return violation("inv9", "effect %q names a role the blueprint flow does not have", e)
		}
	}
	return nil
}

// inv10: the open owner question matches the state.
func inv10(_ Machine, out Outcome) error {
	m := out.Machine
	wantHold, wantAsk := "", false
	if after, ok := strings.CutPrefix(m.State, "hold_"); ok {
		wantHold, wantAsk = after, true
	} else if m.State == Waiting && m.Reason == "access" {
		wantAsk = true
	}
	if m.Hold != wantHold || m.OpenAsk != wantAsk {
		return violation("inv10", "state %s has hold %q open_ask %v", m.State, m.Hold, m.OpenAsk)
	}
	return nil
}

// inv11: merged exactly once, and only by done.
func inv11(_ Machine, out Outcome) error {
	m := out.Machine
	if m.Merged < 0 || m.Merged > 1 || (m.State == Done) != (m.Merged == 1) {
		return violation("inv11", "state %s with merged=%d", m.State, m.Merged)
	}
	return nil
}

// inv12: a waiver always carries a reason and names what it excuses.
func inv12(prev Machine, out Outcome) error {
	for _, w := range out.Machine.Waivers {
		if strings.TrimSpace(w.Reason) == "" {
			return violation("inv12", "waiver %v has no reason", w.Commands)
		}
		for _, f := range w.Failed {
			if !slices.Contains(w.Commands, f) {
				return violation("inv12", "waiver does not name the failed command %q", f)
			}
		}
	}
	if len(out.Machine.Waivers) < len(prev.Waivers) {
		return violation("inv12", "waivers went from %d to %d", len(prev.Waivers), len(out.Machine.Waivers))
	}
	return nil
}

// inv13: after a handoff the owner's continue never buys another repair.
func inv13(prev Machine, out Outcome) error {
	m := out.Machine
	if !m.PostHandoff {
		if prev.PostHandoff && out.RowID != "B101" && out.RowID != "B106" && out.RowID != "B117" {
			return violation("inv13", "post_handoff was cleared")
		}
		return nil
	}
	if m.RepairRounds != RepairCap {
		return violation("inv13", "post_handoff with %d repair rounds", m.RepairRounds)
	}
	if hasPrefixEffect(out.Effects, "create_run:coder") {
		return violation("inv13", "coder started after a handoff: %v", out.Effects)
	}
	if m.NextSession == "repair" {
		return violation("inv13", "a repair session is prepared after a handoff")
	}
	return nil
}
