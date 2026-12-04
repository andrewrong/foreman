package blueprint

import (
	"slices"
	"testing"
)

// coderRunning is a requirement whose plan passed at head "plan-head" and whose
// coder session is running.
func coderRunning(t *testing.T) Machine {
	t.Helper()
	m := mustDecide(t, planned(), dispatchEv("R-1-a1")).Machine
	m = mustDecide(t, m, Event{Name: "plan_ok", Head: "plan-head"}).Machine
	return mustDecide(t, m, dispatchEv("R-1-s1")).Machine
}

// test:plan-ok-keeps-plan-head (D-249): the head the plan gate passed is kept, so
// the check can tell the coder's changes from the author's tests.
func TestPlanOkKeepsPlanHead(t *testing.T) {
	t.Parallel()
	if got := coderRunning(t).PlanHead; got != "plan-head" {
		t.Fatalf("plan head %q, want plan-head", got)
	}
}

// test:coder-objection-rows (D-249): an objection below the cap goes back to the
// plan stage's author session; it counts against its own cap and neither the
// coder's repair rounds nor bad_result nor plan_rounds, which restart. A second
// objection hands the requirement off.
func TestCoderObjectionRows(t *testing.T) {
	t.Parallel()
	m := coderRunning(t)
	m.RepairRounds, m.Counters["bad_result"], m.Counters["plan_rounds"] = 1, 1, 2
	out := mustDecide(t, m, Event{Name: "coder_objection", Detail: "TestSum expects 4"})
	if out.To != Queued || out.Machine.Plan != "pending" || out.Machine.NextSession != "plan" {
		t.Fatalf("to %s plan %q next %q, want queued pending plan", out.To, out.Machine.Plan, out.Machine.NextSession)
	}
	for _, want := range []string{"add_findings:plan", "inc:objections"} {
		if !slices.Contains(out.Effects, want) {
			t.Errorf("effects %v lack %s", out.Effects, want)
		}
	}
	got := out.Machine
	if got.Counters["objections"] != 1 || got.RepairRounds != 1 || got.Counters["bad_result"] != 1 || got.Counters["plan_rounds"] != 0 {
		t.Errorf("objections %d repair_rounds %d bad_result %d plan_rounds %d, want 1 1 1 0",
			got.Counters["objections"], got.RepairRounds, got.Counters["bad_result"], got.Counters["plan_rounds"])
	}
	again := mustDecide(t, got, dispatchEv("R-1-a2"))
	if again.To != TestPlanning || again.Mode != "initial" || again.Session != "R-1-a2" {
		t.Errorf("redispatch: to %s mode %q session %q, want test_planning initial R-1-a2 (D-278)", again.To, again.Mode, again.Session)
	}

	m2 := mustDecide(t, mustDecide(t, again.Machine, Event{Name: "plan_ok", Head: "plan-head-2"}).Machine, dispatchEv("R-1-s2")).Machine
	if m2.PlanHead != "plan-head-2" {
		t.Errorf("plan head %q after the second plan, want plan-head-2", m2.PlanHead)
	}
	last := mustDecide(t, m2, Event{Name: "coder_objection", Detail: "still wrong"})
	if last.To != HandedOff || !slices.Contains(last.Effects, "notify_handoff") {
		t.Errorf("second objection: to %s effects %v, want handed_off with notify_handoff", last.To, last.Effects)
	}
}
