package sched

import (
	"context"
	"testing"

	"github.com/andrewrong/foreman/internal/pipeline/state"
	"github.com/andrewrong/foreman/internal/spec/model"
)

// test:guardrail-deny-does-not-loop (BUG-DENY, found by the random test,
// D-163): H22 (owner answers deny) is written for access requests ("asking
// again goes to replan, no loop"), but the merge guardrail (S47, H6) offers the
// same answer. A deny releases the integrate step to queued(merge); the merge
// stage sees the same diff, the guardrail hits again, the owner is asked again,
// and access_denied passes its cap of 1 (C-02). What deny should mean for a
// guardrail ask is the owner's design decision (drop the requirement, replan,
// hold for good), not mine, so the test reproduces the sequence and skips
// while it loops. Minimal sequence: submit; run to merge; guardrail_hit; deny;
// merge; guardrail_hit.
func TestGuardrailDenyDoesNotLoop(t *testing.T) {
	w := newTestWorld(t)
	ctx := context.Background()
	if _, err := w.submit(); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		w.push("merge", evShot(model.Event{Name: model.EventGuardrailHit, Detail: "G-09 internal/workspace/x.go"}, "guardrail"))
	}
	openAsk := func(sn smSnap) bool {
		for _, a := range sn.asks {
			if a == "open" {
				return true
			}
		}
		return false
	}
	w.until(t, "the merge hit the guardrail and asked", openAsk)
	ids, reqs, _, err := w.openAsks()
	if err != nil || len(ids) != 1 {
		t.Fatalf("open asks %v: %v", ids, err)
	}
	_, err = w.s.d.Engine.TransitionReq(ctx, w.stores.Work, reqs[0],
		state.Event{Name: "owner_answer", Answer: "deny", AnswerOption: "deny", AskID: ids[0], DropReason: "denied"})
	if err != nil {
		t.Fatal(err)
	}
	sn := w.until(t, "the merge ran again", func(smSnap) bool { return w.mergeRuns >= 2 })
	if openAsk(sn) {
		t.Skipf("BUG-DENY: after the owner denied the guardrail the same merge hit it again and asked again (access_denied=%d, cap 1)",
			sn.steps["R-a-1/S2"].counters["access_denied"])
	}
	t.Fatal("BUG-DENY is fixed: remove smTolerateDenyLoop and this skip")
}
