package blueprint

import (
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"
)

// run drives one requirement through Decide and fails the test on any
// unexpected rejection.
type run struct {
	t       *testing.T
	m       Machine
	visited []string
	last    Outcome
}

func newRun(t *testing.T) *run {
	t.Helper()
	r := &run{t: t, m: New()}
	r.do("draft_valid", func(e *Event) { e.Branch = "br" })
	r.visited = r.visited[:1] // the paths below start from the queued coder
	return r
}

// started returns a run that is already coding in session s1.
func started(t *testing.T) *run {
	r := newRun(t)
	r.dispatch()
	return r
}

func (r *run) event(name string, mut ...func(*Event)) Event {
	ev := Event{Name: name, Head: "h2", DepsDone: true, LeaseOK: true, Signature: ""}
	ev.SessionID = fmt.Sprintf("s%d", len(r.m.SessionIDs)+1)
	for _, f := range mut {
		f(&ev)
	}
	return ev
}

func (r *run) do(name string, mut ...func(*Event)) Outcome {
	r.t.Helper()
	out, err := Decide(r.m, r.event(name, mut...))
	if err != nil {
		r.t.Fatalf("%s in %s: %v", name, r.m.State, err)
	}
	if ierr := CheckInvariants(r.m, out); ierr != nil {
		r.t.Fatalf("%s in %s: %v", name, r.m.State, ierr)
	}
	r.m, r.last = out.Machine, out
	r.visited = append(r.visited, out.To)
	return out
}

func (r *run) reject(name string, mut ...func(*Event)) {
	r.t.Helper()
	before := snapshot(r.t, r.m)
	if _, err := Decide(r.m, r.event(name, mut...)); !errors.Is(err, ErrNotApplicable) {
		r.t.Fatalf("%s in %s: want ErrNotApplicable, got %v", name, r.m.State, err)
	}
	if snapshot(r.t, r.m) != before {
		r.t.Fatalf("%s changed the machine on rejection", name)
	}
}

func (r *run) dispatch(mut ...func(*Event)) Outcome {
	r.t.Helper()
	out := r.do("dispatch", mut...)
	if out.To != Coding {
		r.t.Fatalf("dispatch went to %s", out.To)
	}
	return out
}

func (r *run) want(state string) {
	r.t.Helper()
	if r.m.State != state {
		r.t.Fatalf("state %s, want %s (last row %s)", r.m.State, state, r.last.RowID)
	}
}

func sig(s string) func(*Event) { return func(e *Event) { e.Signature = s } }

// toChecking runs the coder to a finished check stage entry.
func (r *run) toChecking() {
	r.do("coder_ok")
	r.want(Checking)
}

// throughStages passes check, review, CI and merge.
func (r *run) throughStages() {
	r.do("check_pass")
	r.do("review_approve")
	r.do("ci_pass")
	r.do("merged")
}

func TestBlueprintSingleSessionToMerge(t *testing.T) {
	r := started(t)
	r.toChecking()
	r.throughStages()
	r.want(Done)
	if len(r.m.SessionIDs) != 1 || r.m.RepairRounds != 0 || r.m.Merged != 1 {
		t.Fatalf("sessions %v rounds %d merged %d", r.m.SessionIDs, r.m.RepairRounds, r.m.Merged)
	}
	if r.last.Effects[0] != "release_session_repo" {
		t.Fatalf("effects %v", r.last.Effects)
	}
}

// fullRecheck asserts the path after a repair visited every stage in order.
func fullRecheck(t *testing.T, visited []string, from int) {
	t.Helper()
	got := []string{}
	for _, s := range visited[from:] {
		if slices.Contains([]string{Checking, Reviewing, CIWait, Merging, Done}, s) {
			got = append(got, s)
		}
	}
	want := []string{Checking, Reviewing, CIWait, Merging, Done}
	if !slices.Equal(got, want) {
		t.Fatalf("stages after repair %v, want %v", got, want)
	}
}

func TestBlueprintRepairRoundOneResumes(t *testing.T) {
	r := started(t)
	r.toChecking()
	r.do("check_fail", sig("a"))
	r.want(Queued)
	if r.m.NextSession != "repair" || r.m.RepairRounds != 1 {
		t.Fatalf("next %q rounds %d", r.m.NextSession, r.m.RepairRounds)
	}
	from := len(r.visited)
	out := r.dispatch()
	if out.Mode != "repair1" || out.Session != "s1" || len(r.m.SessionIDs) != 1 {
		t.Fatalf("round 1 must resume the original session: %+v ids %v", out, r.m.SessionIDs)
	}
	r.toChecking()
	r.throughStages()
	fullRecheck(t, r.visited, from)
}

func TestBlueprintRepairRoundTwoFreshSession(t *testing.T) {
	r := started(t)
	r.toChecking()
	r.do("check_fail", sig("a"))
	r.dispatch()
	r.toChecking()
	r.do("check_fail", sig("b"))
	r.want(Queued)
	if r.m.RepairRounds != 2 {
		t.Fatalf("rounds %d", r.m.RepairRounds)
	}
	if _, err := Decide(r.m, r.event("dispatch", func(e *Event) { e.SessionID = "s1" })); !errors.Is(err, ErrInvalid) {
		t.Fatalf("round 2 reusing the original session id: %v", err)
	}
	if _, err := Decide(r.m, r.event("dispatch", func(e *Event) { e.SessionID = "" })); !errors.Is(err, ErrInvalid) {
		t.Fatalf("round 2 without a session id: %v", err)
	}
	from := len(r.visited)
	out := r.dispatch(func(e *Event) { e.SessionID = "s2" })
	if out.Mode != "repair2" || out.Session != "s2" || !slices.Equal(r.m.SessionIDs, []string{"s1", "s2"}) {
		t.Fatalf("round 2 must be a fresh session: %+v ids %v", out, r.m.SessionIDs)
	}
	r.toChecking()
	r.throughStages()
	fullRecheck(t, r.visited, from)
	if r.m.Branch != "br" {
		t.Fatalf("branch changed to %q", r.m.Branch)
	}
}

func TestBlueprintBothRoundsFailHandoff(t *testing.T) {
	r := started(t)
	r.toChecking()
	r.do("check_fail", sig("a"))
	r.dispatch()
	r.toChecking()
	r.do("check_fail", sig("b"))
	r.dispatch(func(e *Event) { e.SessionID = "s2" })
	r.toChecking()
	out := r.do("check_fail", sig("c"), func(e *Event) { e.Head = "h9" })
	if out.RowID != "B44" || r.m.State != HandedOff || r.m.RepairRounds != 2 || r.m.HandoffHead != "h9" {
		t.Fatalf("row %s state %s rounds %d head %q", out.RowID, r.m.State, r.m.RepairRounds, r.m.HandoffHead)
	}
	if !slices.Contains(out.Effects, "add_findings:check") || !slices.Contains(out.Effects, "notify_handoff") {
		t.Fatalf("handoff must carry the failure output: %v", out.Effects)
	}
}

func TestBlueprintReviewRejectRepairsThenFullRecheck(t *testing.T) {
	r := started(t)
	r.toChecking()
	r.do("check_pass")
	r.do("review_changes", sig("r1"))
	r.want(Queued)
	from := len(r.visited)
	r.dispatch()
	r.toChecking()
	r.throughStages()
	fullRecheck(t, r.visited, from)
}

func TestBlueprintCiFailRepairsThenFullRecheck(t *testing.T) {
	r := started(t)
	r.toChecking()
	r.do("check_pass")
	r.do("review_approve")
	r.m.Counters["ci_extensions"] = 3
	r.do("ci_fail", sig("c1"))
	r.want(Queued)
	if r.m.Counters["ci_extensions"] != 0 || r.m.RepairRounds != 1 {
		t.Fatalf("ci_extensions %d rounds %d", r.m.Counters["ci_extensions"], r.m.RepairRounds)
	}
	from := len(r.visited)
	r.dispatch()
	r.toChecking()
	r.throughStages()
	fullRecheck(t, r.visited, from)
}

func TestBlueprintMergeConflictRepairs(t *testing.T) {
	r := started(t)
	r.toChecking()
	r.do("check_pass")
	r.do("review_approve")
	r.do("ci_pass")
	r.do("merge_conflict", sig("m1"))
	r.want(Queued)
	r.dispatch()
	r.toChecking()
	r.throughStages()
}

func TestBlueprintRepeatSignatureHandsOff(t *testing.T) {
	r := started(t)
	r.toChecking()
	r.do("check_fail", sig("same"))
	r.dispatch()
	r.toChecking()
	out := r.do("check_fail", sig("same"))
	if out.RowID != "B43" || r.m.State != HandedOff || r.m.RepairRounds != 1 {
		t.Fatalf("row %s state %s rounds %d", out.RowID, r.m.State, r.m.RepairRounds)
	}
	// The same rule holds for the other repair triggers.
	r = started(t)
	r.toChecking()
	r.do("check_fail", sig("x"))
	r.dispatch()
	r.toChecking()
	r.do("check_pass")
	if got := r.do("review_changes", sig("x")); got.RowID != "B52" {
		t.Fatalf("row %s", got.RowID)
	}
}

func TestBlueprintTurnSegmentsResume(t *testing.T) {
	r := started(t)
	if r.last.Segment != TurnSegment || r.last.Mode != "initial" {
		t.Fatalf("first segment %+v", r.last)
	}
	for i, wantSeg := range []int{40, 20} {
		out := r.do("max_turns", func(e *Event) { e.Turns = TurnSegment })
		if i == 0 && (out.RowID != "B25" || r.m.State != Queued || r.m.RepairRounds != 0) {
			t.Fatalf("segment %d: row %s state %s rounds %d", i, out.RowID, r.m.State, r.m.RepairRounds)
		}
		if i == 1 {
			break
		}
		next := r.dispatch()
		if next.Mode != "continue" || next.Session != "s1" || next.Segment != 40 || len(r.m.SessionIDs) != 1 {
			t.Fatalf("resume %+v", next)
		}
		_ = wantSeg
	}
	// Turns 80 so far; the last segment is cut to the ceiling.
	next := r.dispatch()
	if next.Segment != 20 || next.Mode != "continue" {
		t.Fatalf("last segment %+v", next)
	}
}

func TestBlueprintTurnCapAsksOwner(t *testing.T) {
	r := started(t)
	for range 2 {
		r.do("max_turns", func(e *Event) { e.Turns = 40 })
		r.dispatch()
	}
	out := r.do("max_turns", func(e *Event) { e.Turns = 20 })
	if out.RowID != "B26" || r.m.State != HoldTurns || r.m.Turns != 100 || !r.m.OpenAsk || r.m.Hold != "turns" {
		t.Fatalf("row %s state %s turns %d ask %v hold %q", out.RowID, r.m.State, r.m.Turns, r.m.OpenAsk, r.m.Hold)
	}
	r.reject("dispatch")
	r.reject("owner_raise_cost", func(e *Event) { e.Amount = 50 })
}

func TestBlueprintTurnHoldContinueGrantsMore(t *testing.T) {
	r := started(t)
	r.do("max_turns", func(e *Event) { e.Turns = 100 })
	r.want(HoldTurns)
	r.do("owner_continue")
	r.want(Queued)
	if r.m.TurnCeiling != 200 || r.m.OpenAsk || r.m.Hold != "" || r.m.NextSession != "continue" {
		t.Fatalf("ceiling %d ask %v hold %q next %q", r.m.TurnCeiling, r.m.OpenAsk, r.m.Hold, r.m.NextSession)
	}
	if out := r.dispatch(); out.Segment != 40 || out.Mode != "continue" {
		t.Fatalf("%+v", out)
	}
	r.do("max_turns", func(e *Event) { e.Turns = 40 })
	r.want(Queued) // 140 < 200: not asked again
	r.dispatch()
	r.do("max_turns", func(e *Event) { e.Turns = 20 })
	r.want(Queued)
	r.dispatch()
	r.do("max_turns", func(e *Event) { e.Turns = 40 })
	r.want(HoldTurns) // reaches 200: asks again
	r.do("owner_continue", func(e *Event) { e.TurnGrant = 50 })
	if r.m.TurnCeiling != 250 {
		t.Fatalf("owner-chosen grant: ceiling %d", r.m.TurnCeiling)
	}
	r.dispatch()
	r.do("max_turns", func(e *Event) { e.Turns = 50 })
	r.want(HoldTurns)
	out := r.do("owner_split")
	if out.RowID != "B91" || r.m.State != Dropped || r.m.DropReason != "owner_split" {
		t.Fatalf("row %s state %s reason %q", out.RowID, r.m.State, r.m.DropReason)
	}
}

func TestBlueprintTurnsCountCoderOnly(t *testing.T) {
	r := started(t)
	r.do("coder_ok", func(e *Event) { e.Turns = 30 })
	r.do("check_fail", sig("a"), func(e *Event) { e.Turns = 999 }) // not a coder event: ignored
	r.dispatch()
	r.do("coder_ok", func(e *Event) { e.Turns = 12 })
	r.do("check_pass", func(e *Event) { e.Turns = 500 })
	r.do("review_approve", func(e *Event) { e.Turns = 500 })
	if r.m.Turns != 42 {
		t.Fatalf("coder turns %d, want 42 (repair session counts, reviewer and checks do not)", r.m.Turns)
	}
}

func TestBlueprintCostFuseAsksOwner(t *testing.T) {
	r := newRun(t)
	r.m.CostRaises = 1 // D-299: the first breach is raised by itself, the hold is for a later one
	r.m.CostByRole["intake"] = 5.01
	out := r.do("dispatch")
	if out.RowID != "B03" || r.m.State != HoldCost || len(r.m.SessionIDs) != 0 || out.Mode != "" || !r.m.OpenAsk {
		t.Fatalf("row %s state %s sessions %v mode %q", out.RowID, r.m.State, r.m.SessionIDs, out.Mode)
	}
	r = started(t)
	r.toChecking()
	r.m.CostRaises = 1
	r.m.CostByRole["coder"] = 5.5
	out = r.do("check_pass")
	if out.RowID != "B41" || r.m.State != HoldCost || r.m.ResumeStage != Reviewing {
		t.Fatalf("row %s state %s resume %s", out.RowID, r.m.State, r.m.ResumeStage)
	}
	for _, e := range out.Effects {
		if e == "create_run:reviewer" {
			t.Fatal("a reviewer session must not start over the cost cap")
		}
	}
}

func TestBlueprintCostHoldContinueNeedsRaise(t *testing.T) {
	r := newRun(t)
	r.m.CostRaises = 1
	r.m.CostByRole["coder"] = 6
	r.do("dispatch")
	r.want(HoldCost)
	r.reject("owner_raise_cost", func(e *Event) { e.Amount = 6 })
	r.reject("owner_raise_cost", func(e *Event) { e.Amount = 5 })
	r.reject("owner_continue")
	r.do("owner_raise_cost", func(e *Event) { e.Amount = 6.01 })
	r.want(Queued)
	if r.m.CostCap != 6.01 || r.m.OpenAsk || r.m.Hold != "" {
		t.Fatalf("cap %v ask %v hold %q", r.m.CostCap, r.m.OpenAsk, r.m.Hold)
	}
	r.dispatch()
}

func TestBlueprintCostSumsAllSessions(t *testing.T) {
	m := New()
	for role, c := range map[string]float64{"intake": 2, "coder": 2, "reviewer": 1.5} {
		m.AddCost(role, c)
	}
	if got := m.CostTotal(); got != 5.5 {
		t.Fatalf("total %v", got)
	}
	r := newRun(t)
	r.m.CostRaises = 1
	r.m.AddCost("intake", 2)
	r.m.AddCost("coder", 2)
	r.dispatch() // 4: under the cap, not over for any single role either way
	r.toChecking()
	r.m.AddCost("reviewer", 1.5) // 5.5 across roles; no single role is over 5
	if out := r.do("check_pass"); out.RowID != "B41" {
		t.Fatalf("row %s, want the cost hold on the summed cost", out.RowID)
	}
	// Exactly at the cap is not over it.
	e := New()
	e.State, e.Branch = Queued, "br"
	e.AddCost("coder", 5)
	if out, err := Decide(e, Event{Name: "dispatch", DepsDone: true, LeaseOK: true, SessionID: "s1"}); err != nil || out.RowID != "B06" {
		t.Fatalf("at the cap: %v %s", err, out.RowID)
	}
}

func TestBlueprintEnvBlockedHoldsOwner(t *testing.T) {
	r := started(t)
	out := r.do("coder_env_blocked")
	if out.RowID != "B23" || r.m.State != HoldEnv || r.m.RepairRounds != 0 || r.m.Counters["env_blocks"] != 1 || !r.m.OpenAsk {
		t.Fatalf("row %s state %s rounds %d env %d", out.RowID, r.m.State, r.m.RepairRounds, r.m.Counters["env_blocks"])
	}
	for _, e := range out.Effects {
		if e == "start_check" {
			t.Fatal("env_blocked must not reach check")
		}
	}
	r.reject("coder_ok")
	r.do("owner_continue")
	r.want(Queued)
	if got := r.dispatch(); got.Mode != "continue" || got.Session != "s1" {
		t.Fatalf("%+v", got)
	}
	r.do("coder_env_blocked")
	r.do("owner_continue")
	r.dispatch()
	r.do("coder_env_blocked") // third
	r.do("owner_continue")
	r.dispatch()
	if got := r.do("coder_env_blocked"); got.RowID != "B24" || r.m.State != HandedOff {
		t.Fatalf("fourth block: row %s state %s", got.RowID, r.m.State)
	}
	if r.m.RepairRounds != 0 {
		t.Fatalf("env blocks must not count repair rounds, got %d", r.m.RepairRounds)
	}
}

func TestBlueprintWaiverWithoutReasonRejected(t *testing.T) {
	r := started(t)
	bad := []struct {
		name string
		mut  func(*Event)
	}{
		{"no waiver", func(e *Event) { e.L0Failed = []string{"lint"} }},
		{"empty reason", func(e *Event) {
			e.L0Failed = []string{"lint"}
			e.Waiver = &Waiver{Commands: []string{"lint"}, Reason: "  "}
		}},
		{"unnamed failure", func(e *Event) {
			e.L0Failed = []string{"lint", "arch"}
			e.Waiver = &Waiver{Commands: []string{"lint"}, Reason: "lint is flaky here"}
		}},
	}
	for _, c := range bad {
		before := snapshot(t, r.m)
		if _, err := Decide(r.m, r.event("coder_ok", c.mut)); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: want ErrInvalid, got %v", c.name, err)
		}
		if snapshot(t, r.m) != before {
			t.Errorf("%s changed the machine", c.name)
		}
	}
	r.do("coder_ok", func(e *Event) {
		e.L0Failed = []string{"lint", "arch"}
		e.Waiver = &Waiver{Commands: []string{"arch", "lint", "extra"}, Reason: "tool missing in sandbox"}
	})
	if len(r.m.Waivers) != 1 || len(r.m.Waivers[0].Failed) != 2 {
		t.Fatalf("waivers %+v", r.m.Waivers)
	}
	r.reject("coder_ok")
}

func TestBlueprintBadResultResumesSameSession(t *testing.T) {
	r := started(t)
	out := r.do("bad_result")
	if out.RowID != "B21" || r.m.State != Queued || r.m.RepairRounds != 0 || r.m.Counters["bad_result"] != 1 {
		t.Fatalf("row %s state %s rounds %d", out.RowID, r.m.State, r.m.RepairRounds)
	}
	if got := r.dispatch(); got.Mode != "continue" || got.Session != "s1" || len(r.m.SessionIDs) != 1 {
		t.Fatalf("bad result must resume the same session: %+v ids %v", got, r.m.SessionIDs)
	}
	r.do("bad_result")
	r.dispatch()
	if got := r.do("bad_result"); got.RowID != "B22" || r.m.State != HandedOff {
		t.Fatalf("third bad result: row %s state %s", got.RowID, r.m.State)
	}
	// Any valid result resets the counter.
	r = started(t)
	r.do("bad_result")
	r.dispatch()
	r.toChecking()
	if r.m.Counters["bad_result"] != 0 {
		t.Fatalf("bad_result not reset by a valid result: %d", r.m.Counters["bad_result"])
	}
}

func TestBlueprintInfraBackoffThenHandoff(t *testing.T) {
	r := started(t)
	for i, want := range []time.Duration{time.Minute, 5 * time.Minute, 15 * time.Minute, 30 * time.Minute} {
		out := r.do("infra")
		if r.m.State != Waiting || r.m.Reason != "infra" || out.Deadline != want {
			t.Fatalf("infra %d: state %s reason %s deadline %v, want %v", i+1, r.m.State, r.m.Reason, out.Deadline, want)
		}
		r.do("deadline_passed")
		r.want(Queued)
		r.dispatch()
	}
	if out := r.do("infra"); out.RowID != "B28" || r.m.State != HandedOff {
		t.Fatalf("fifth infra: row %s state %s", out.RowID, r.m.State)
	}
	if r.m.RepairRounds != 0 {
		t.Fatalf("infra counted a repair round")
	}
}

func TestBlueprintGuardrailHoldGrantOrDrop(t *testing.T) {
	to := func() *run {
		r := started(t)
		r.toChecking()
		r.do("check_pass")
		r.do("review_approve")
		r.do("ci_pass")
		return r
	}
	r := to()
	out := r.do("guardrail_hit", func(e *Event) { e.Head = "g1" })
	if out.RowID != "B74" || r.m.State != HoldGuardrail || !r.m.OpenAsk {
		t.Fatalf("row %s state %s", out.RowID, r.m.State)
	}
	out = r.do("owner_grant", func(e *Event) { e.Head = "g1" })
	if out.RowID != "B94" || r.m.State != Merging || r.m.ApprovedSHA != "g1" || r.m.OpenAsk {
		t.Fatalf("row %s state %s approved %q", out.RowID, r.m.State, r.m.ApprovedSHA)
	}
	r.reject("guardrail_hit", func(e *Event) { e.Head = "g1" }) // already approved at this head
	r.do("guardrail_hit", func(e *Event) { e.Head = "g2" })     // a new head asks again
	r.want(HoldGuardrail)
	out = r.do("owner_drop", func(e *Event) { e.Reason = "not wanted" })
	if r.m.State != Dropped || r.m.DropReason != "not wanted" || r.m.OpenAsk {
		t.Fatalf("state %s reason %q", r.m.State, r.m.DropReason)
	}
	r = to()
	if _, err := Decide(r.m, r.event("owner_drop", func(e *Event) { e.Reason = "" })); !errors.Is(err, ErrInvalid) {
		t.Fatalf("drop without reason: %v", err)
	}
}

func TestBlueprintGuardPrecedenceCostDepsLease(t *testing.T) {
	cases := []struct {
		cost            float64
		deps, lease, ok bool
		row, reason     string
	}{
		{9, false, false, false, "B03", ""},
		{9, true, true, false, "B03", ""},
		{1, false, false, false, "B04", "deps"},
		{1, false, true, false, "B04", "deps"},
		{1, true, false, false, "B05", "quota"},
		{1, true, true, true, "B06", ""},
	}
	for _, c := range cases {
		r := newRun(t)
		r.m.CostRaises = 1
		r.m.CostByRole["coder"] = c.cost
		out := r.do("dispatch", func(e *Event) { e.DepsDone, e.LeaseOK = c.deps, c.lease })
		if out.RowID != c.row || r.m.Reason != c.reason {
			t.Errorf("cost %v deps %v lease %v: row %s reason %q", c.cost, c.deps, c.lease, out.RowID, r.m.Reason)
		}
	}
}
