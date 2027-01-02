package blueprint

import (
	"fmt"
	"maps"
	"math"
	"slices"
	"strconv"
	"strings"
)

// New returns the machine of a draft that has just arrived.
func New() Machine {
	return Machine{State: Drafted, TurnCeiling: BudgetOf(0).Turns, CostCap: BudgetOf(0).CostUSD, Counters: map[string]int{}, CostByRole: map[string]float64{}}
}

// CostTotal is the cost summed over every model session of the requirement.
func (m Machine) CostTotal() float64 {
	t := 0.0
	for _, c := range m.CostByRole {
		t += c
	}
	return t
}

// RaisedCap is the cap an owner raise sets (D-283): one raise step above the
// higher of the current cap and the spend, so the raise always leaves headroom.
func (m Machine) RaisedCap() float64 {
	return math.Max(m.CostCap, m.CostTotal()) + CostRaiseUSD
}

// Raised reports whether the requirement's cost cap was raised before, by the
// owner or by the automatic first raise (D-299). A cap above its start with
// no counter is a raise made before the counter existed.
func (m Machine) Raised() bool {
	// The tolerance absorbs float sums: a widened cap equals base plus its parts
	// only up to rounding (D-651), and a real raise is whole dollars.
	return m.CostRaises > 0 || m.CostCap > m.CostBase+m.baseCap()+1e-9
}

// AddCost records the cost of one finished model session under its role.
func (m *Machine) AddCost(role string, usd float64) {
	if m.CostByRole == nil {
		m.CostByRole = map[string]float64{}
	}
	m.CostByRole[role] += usd
}

// stageOrder is the order of the stages a repair must pass again (inv6).
func stageOrder() []string { return []string{Checking, Reviewing, CIWait, Merging} }

// validResults are the events that carry a usable result: they reset the
// bad_result and infra counters (state-machine.yaml blueprint.caps).
func isValidResult(event string) bool {
	return slices.Contains([]string{"coder_ok", "max_turns", "check_pass", "check_fail", "review_approve",
		"review_changes", "ci_pass", "ci_fail", "merged", "merge_conflict", "merge_back_conflict"}, event)
}

func (m Machine) clone() Machine {
	c := m
	c.Signatures = slices.Clone(m.Signatures)
	c.SessionIDs = slices.Clone(m.SessionIDs)
	c.Pending = slices.Clone(m.Pending)
	c.ResumedReleases = slices.Clone(m.ResumedReleases)
	c.Counters = maps.Clone(m.Counters)
	if c.Counters == nil {
		c.Counters = map[string]int{}
	}
	c.CostByRole = maps.Clone(m.CostByRole)
	if c.CostByRole == nil {
		c.CostByRole = map[string]float64{}
	}
	c.Waivers = nil
	for _, w := range m.Waivers {
		c.Waivers = append(c.Waivers, Waiver{Commands: slices.Clone(w.Commands), Reason: w.Reason, Failed: slices.Clone(w.Failed)})
	}
	return c
}

// counterOf names the counter a "counter" guard refers to for (state, event).
func counterOf(state, event string) string {
	switch event {
	case "bad_result", "infra", "silent", "base_moved":
		if event == "base_moved" {
			return "base_moves"
		}
		return event
	case "suite_unproven": // D-732
		return "suite_rechecks"
	case "mark_needs_owner": // D-709
		return "mark_rounds"
	case "coder_env_blocked":
		return "env_blocks"
	case "access_request":
		return "access_requests"
	case "ci_fail": // D-449: a base-red failure counts its own waits; D-304: only the at-cap rows that may grant the one extra round carry a counter guard
		return "ci_extra_round"
	case "deadline_passed": // D-362 1: only ci_wait's rows carry a counter guard on it
		return "ci_never"
	case "ci_progress":
		if state == Merging {
			return "merge_waits"
		}
		return "ci_extensions"
	}
	return ""
}

// guardValue evaluates one guard dimension of the table for (m, ev).
func guardValue(dim string, m Machine, ev Event) string {
	pick := func(b bool, yes, no string) string {
		if b {
			return yes
		}
		return no
	}
	switch dim {
	case "cost":
		return pick(m.CostTotal() > m.CostCap, "over", "ok")
	case "deps":
		return pick(ev.DepsDone, "done", "pending")
	case "lease":
		return pick(ev.LeaseOK, "ok", "wait")
	case "rounds":
		return pick(m.RepairRounds >= RepairCap, "at_cap", "below")
	case "repeat":
		// a mechanically fixable failure is never a repeat: the cap bounds it (D-454 4)
		return pick(!ev.Mechanical && ev.Signature != "" && slices.Contains(m.Signatures, ev.Signature), "seen", "new")
	case "turns":
		return pick(m.Turns+max(ev.Turns, 0) >= m.TurnCeiling, "at_ceiling", "below_ceiling")
	case "counter":
		name := counterOf(m.State, ev.Name)
		if ev.Name == "ci_fail" && ev.BaseRed {
			name = "base_red_waits"
		}
		if (name == "ci_extra_round" || name == "mark_rounds") && m.PostHandoff { // D-223 4, inv13: after the owner's continue nothing is repaired automatically
			return "at_cap"
		}
		return pick(m.Counters[name] >= Cap(name) || name == "infra" && sameInfra(m, ev) >= SameInfraLimit, "at_cap", "below")
	case "fault":
		return pick(resumable(m, ev), "resumable", "held")
	case "source": // D-449, D-684
		if ev.CIQuota {
			return "quota"
		}
		return pick(ev.BaseRed, "base", "own")
	case "reason":
		return m.Reason
	case "amount":
		return pick(ev.Amount > m.CostTotal(), "raises", "not_raises")
	case "granted":
		return pick(ev.Head != "" && ev.Head == m.ApprovedSHA, "already", "new")
	case "branch":
		return pick(ev.Head != "" && ev.Head != m.HandoffHead, "moved", "unchanged")
	case "plan":
		return pick(m.Plan == "pending", "pending", "done")
	case "from": // D-291: a hand-off from coding never produced an accepted result
		switch {
		case m.HandoffFrom == Coding, len(m.SessionIDs) == 0 && (m.HandoffFrom == Waiting || m.HandoffFrom == Queued): // D-509: a requirement that never started a session has nothing to repair or resume
			return "coding"
		case m.HandoffPublished: // D-741
			return "published"
		case m.HandoffConflict: // D-298
			return "conflict"
		}
		return "other"
	case "parts": // D-593: the part being reviewed is the last one of its bundle (an ordinary requirement is its own last part)
		return pick(m.PartIdx+1 < m.PartsTotal, "more", "last")
	case "reminded":
		return pick(m.Counters["hold_reminders"] >= 1, "yes", "no")
	}
	return ""
}

// match returns the one table row for (m, ev), or nil.
func match(m Machine, ev Event) *Row {
	table := Table()
	for i := range table {
		row := &table[i]
		if row.Event != ev.Name || !slices.Contains(row.From, m.State) {
			continue
		}
		ok := true
		for dim, want := range row.Guard {
			if guardValue(dim, m, ev) != want {
				ok = false
				break
			}
		}
		if ok {
			return row
		}
	}
	return nil
}

// Decide applies one event to m. It is pure: m is not changed, and an event the
// table does not list in m's state and guards returns ErrNotApplicable with the
// zero Outcome (nothing is written, no counter is consumed).
func Decide(m Machine, ev Event) (Outcome, error) {
	row := match(m, ev)
	if row == nil {
		return Outcome{}, ErrNotApplicable
	}
	var auto []string
	if row.Guard["cost"] == "over" && !m.Raised() { // D-299: the first breach raises the cap by itself, then the cost: ok row applies
		m.CostCap, m.CostRaises = m.RaisedCap(), m.CostRaises+1
		if row = match(m, ev); row == nil {
			return Outcome{}, ErrNotApplicable
		}
		auto = []string{"auto_raise_cost"}
	}
	n := m.clone()
	out := Outcome{RowID: row.ID, From: m.State, Effects: auto}
	to := row.To
	switch to {
	case "same":
		to = m.State
	case "resume_stage":
		if m.ResumeStage == "" {
			return Outcome{}, fmt.Errorf("%w: %s has no resume stage", ErrInvalid, row.ID)
		}
		to = m.ResumeStage
	}
	if err := validate(row, m, ev); err != nil {
		return Outcome{}, err
	}
	if m.State == Coding && ev.Name != "owner_drop" {
		n.Turns += max(ev.Turns, 0)
	}
	if isValidResult(ev.Name) {
		delete(n.Counters, "bad_result")
		delete(n.Counters, "infra")
		n.InfraKey, n.InfraSame, n.ResumedFault = "", 0, ""
	}
	if ev.Name == "infra" {
		n.InfraKey, n.InfraSame = errorKey(ev.Detail), sameInfra(m, ev)
	}
	for _, e := range row.Effects {
		out.Effects = append(out.Effects, e)
		if EffectKind(e) == "" {
			return Outcome{}, fmt.Errorf("%w: %s names effect %q that nothing carries out", ErrInvalid, row.ID, e)
		}
		if err := applyEffect(&n, m, ev, e); err != nil {
			return Outcome{}, fmt.Errorf("%s: %w", row.ID, err)
		}
	}
	if row.To == "resume_stage" {
		out.Effects = append(out.Effects, "resume:"+to)
	}
	if row.ID == "B01" {
		n.Branch = ev.Branch
	}
	if row.ID == "B20" && len(ev.L0Failed) > 0 {
		n.Waivers = append(n.Waivers, Waiver{Commands: slices.Clone(ev.Waiver.Commands), Reason: strings.TrimSpace(ev.Waiver.Reason), Failed: slices.Clone(ev.L0Failed)})
	}
	if to == Coding {
		if err := startSession(&n, &out, ev); err != nil {
			return Outcome{}, fmt.Errorf("%s: %w", row.ID, err)
		}
	}
	enter(&n, m, to, ev)
	out.To, out.Machine = to, n
	out.Deadline = BoundOf(n, ev.ResetsIn)
	return out, nil
}

// validate rejects events whose own input is unusable.
func validate(row *Row, m Machine, ev Event) error {
	bad := func(f string, a ...any) error { return fmt.Errorf("%w: %s", ErrInvalid, fmt.Sprintf(f, a...)) }
	switch row.ID {
	case "B01":
		if ev.Branch == "" {
			return bad("draft_valid without a branch")
		}
	case "B20":
		if len(ev.L0Failed) == 0 {
			return nil
		}
		w := ev.Waiver
		if w == nil || strings.TrimSpace(w.Reason) == "" {
			return bad("failed L0 commands %v need a waiver with a reason", ev.L0Failed)
		}
		for _, c := range ev.L0Failed {
			if !slices.Contains(w.Commands, c) {
				return bad("the waiver does not name the failed command %q", c)
			}
		}
	case "B74", "B94":
		if ev.Head == "" {
			return bad("%s without a head", ev.Name)
		}
	case "B121":
		if !m.Revisable() {
			return bad("%s: the hand-off takes no resubmitted parts", ev.Name)
		}
	case "B99":
		if strings.TrimSpace(ev.Reason) == "" {
			return bad("owner_drop needs a reason")
		}
	}
	return nil
}

// applyEffect applies the state-changing effects of a row; the others are
// markers for the transaction layer and pass through.
func applyEffect(n *Machine, old Machine, ev Event, e string) error {
	switch {
	case strings.HasPrefix(e, "inc:"):
		name := strings.TrimPrefix(e, "inc:")
		if name == "repair_rounds" || name == "ci_extra_round" {
			if name == "repair_rounds" {
				n.RepairRounds++
			} else { // D-304: the extra CI round has its own counter, the general budget stays at its cap
				n.Counters[name]++
			}
			n.RepairKind = ev.Name
			if ev.Signature != "" {
				n.Signatures = append(n.Signatures, ev.Signature)
			}
			n.Pending = stageOrder()
			return nil
		}
		n.Counters[name]++
	case strings.HasPrefix(e, "reset:"):
		name := strings.TrimPrefix(e, "reset:")
		delete(n.Counters, name)
		if name == "infra" {
			n.InfraKey, n.InfraSame = "", 0
		}
		if name == "ci_extensions" { // D-362 1: a CI verdict or a repair ends the ci_wait, so its "never started" wait too
			delete(n.Counters, "ci_never")
		}
	case strings.HasPrefix(e, "set:"):
		return applySet(n, ev, strings.TrimPrefix(e, "set:"))
	case strings.HasPrefix(e, "req_hold:owner:"):
		n.Hold, n.OpenAsk = strings.TrimPrefix(e, "req_hold:owner:"), true
	case e == "create_owner_ask":
		n.OpenAsk = true
	case e == "release_hold":
		n.Hold, n.OpenAsk = "", false
	case e == "record_resume_stage":
		n.ResumeStage = old.State
		if old.State == Coding {
			n.ResumeStage = Queued
		}
	case e == "set_budget": // D-642: the tier's start, never below what is stored
		b := BudgetOf(ev.EstLines)
		if n.OpusCap {
			b.CostUSD *= opusCapFactor
		}
		n.TurnCeiling = max(n.TurnCeiling, b.Turns)
		n.CostCap, n.BaseCap = max(n.CostCap, b.CostUSD), b.CostUSD
	case e == "add_turn_ceiling":
		n.TurnCeiling += TurnStep
		if ev.TurnGrant > 0 {
			n.TurnCeiling += ev.TurnGrant - TurnStep
		}
	case e == "advance_part": // D-593: the next part starts on the same branch with a budget of its own
		n.PartIdx++
		n.startOver()
		n.CostBase = old.CostTotal()
		b := BudgetOf(ev.EstLines)
		n.CostCap, n.BaseCap, n.CostRaises, n.OpusCap = n.CostBase+b.CostUSD, b.CostUSD, 0, false
		n.TurnCeiling = max(old.TurnCeiling, old.Turns+b.Turns)
	case e == "start_over": // D-713: the corrected part gets fresh repair rounds
		n.startOver()
	case e == "drop_requirement":
		n.DropReason = strings.TrimSpace(ev.Reason)
	}
	return nil
}

// startOver forgets what the machine counted against the part's earlier work.
func (m *Machine) startOver() {
	m.RepairRounds, m.Signatures, m.Counters, m.Pending, m.PostHandoff, m.RepairKind = 0, nil, map[string]int{}, nil, false, ""
	m.InfraKey, m.InfraSame, m.ResumedFault = "", 0, ""
}

func applySet(n *Machine, ev Event, kv string) error {
	k, v, _ := strings.Cut(kv, "=")
	switch k {
	case "next_session":
		n.NextSession = v
	case "reason":
		n.Reason = v
	case "resume_stage":
		n.ResumeStage = v
	case "last_reviewed_sha":
		n.ReviewedSHA = ev.Head
	case "cost_cap":
		n.CostCap = ev.Amount
		n.CostRaises++
	case "guardrail_approved_sha":
		n.ApprovedSHA = ev.Head
	case "repair_rounds":
		n.RepairRounds = RepairCap
		if v == "spent" { // D-741: no coder is left, and no stage is redone
			return nil
		}
		if v == "retry" { // D-243: the owner's retry starts over with one fresh round
			n.RepairRounds, n.Signatures, n.PostHandoff = 1, nil, false
		}
		n.Pending = stageOrder()
	case "parts":
		n.PartsTotal = ev.Parts
	case "plan":
		n.Plan = v
	case "post_handoff":
		b, err := strconv.ParseBool(v)
		if err != nil {
			return err
		}
		n.PostHandoff = b
	case "resumed": // this release has had its try; the same fault coming back is recognised
		n.ResumedFault, n.ResumedReleases = n.Fault, append(n.ResumedReleases, ev.Release)
	case "dropped_reason":
		n.DropReason = v
	default:
		return fmt.Errorf("unknown set effect %q", kv)
	}
	return nil
}

// startSession decides which coder session a dispatch into coding runs.
func startSession(n *Machine, out *Outcome, ev Event) error {
	bad := func(f string, a ...any) error { return fmt.Errorf("%w: %s", ErrInvalid, fmt.Sprintf(f, a...)) }
	next := n.NextSession
	if next == "" {
		next = "continue"
		if len(n.SessionIDs) == 0 {
			next = "initial"
		}
	}
	if len(n.SessionIDs) == 0 { // D-509: a stored continue or repair with no session behind it is a first session
		next = "initial"
	}
	fresh := func() error {
		if ev.SessionID == "" || slices.Contains(n.SessionIDs, ev.SessionID) {
			return bad("%s needs a new session id, got %q", next, ev.SessionID)
		}
		n.SessionIDs = append(n.SessionIDs, ev.SessionID)
		out.Session = ev.SessionID
		return nil
	}
	switch {
	case next == "initial" && len(n.SessionIDs) == 0:
		out.Mode = "initial"
		if err := fresh(); err != nil {
			return err
		}
	case (next == "continue" || next == "initial") && len(n.SessionIDs) > 0:
		// initial with a session already is a legacy requirement resumed by the owner
		// (D-282): its own session carries on.
		out.Mode, out.Session = "continue", n.SessionIDs[len(n.SessionIDs)-1]
	case next == "repair" && n.RepairRounds >= 1 && len(n.SessionIDs) > 0:
		// D-301: every repair round is a new session; the handoff note carries the history.
		out.Mode = "repair"
		if err := fresh(); err != nil {
			return err
		}
		n.FreshRepair = true
	case next == "part" && len(n.SessionIDs) > 0:
		// D-593: every part is a new session on the same branch; the part's own spec is its brief.
		out.Mode = "part"
		if err := fresh(); err != nil {
			return err
		}
	default:
		return bad("cannot start a %s session (rounds %d, sessions %d)", next, n.RepairRounds, len(n.SessionIDs))
	}
	if out.Mode != "repair" {
		n.FreshRepair = false
	}
	out.Segment = TurnSegment
	if left := n.TurnCeiling - n.Turns; left > 0 {
		out.Segment = min(TurnSegment, left)
	}
	n.Active = out.Session
	return nil
}

// enter finishes the move into state to: bookkeeping that follows from the
// target state alone.
func enter(n *Machine, old Machine, to string, ev Event) {
	n.State = to
	if to != Coding {
		n.Active = ""
	}
	if to == Coding {
		n.NextSession = ""
	}
	if to != Waiting {
		n.Reason = ""
	}
	if after, ok := strings.CutPrefix(to, "hold_"); ok {
		n.Hold, n.OpenAsk = after, true
	} else {
		n.Hold, n.OpenAsk = "", to == Waiting && n.Reason == "access"
	}
	if to != old.State {
		if strings.HasPrefix(to, "hold_") || to == HandedOff {
			delete(n.Counters, "hold_reminders")
		}
		if len(n.Pending) > 0 && n.Pending[0] == to {
			n.Pending = n.Pending[1:]
		}
	}
	if to != old.State {
		n.Fault, n.HandoffClass = "", ""
		if to == HandedOff {
			n.HandoffClass = handoffClass(ev)
		}
		if to == HandedOff && foremanFault(ev) {
			n.Fault, n.FaultRelease = ev.Name+"|"+errorKey(ev.Detail), ev.Release
		}
	}
	switch to {
	case HandedOff:
		n.NextSession = ""
		if old.State != HandedOff {
			n.HandoffHead = ev.Head
			n.HandoffFrom, n.HandoffEvent = old.State, ev.Name
			n.HandoffConflict = ev.Conflict
			n.HandoffPublished = ev.Published
		}
		n.Pending = nil
	case Dropped:
		n.Pending = nil
	case Done:
		n.Merged++
	}
}
