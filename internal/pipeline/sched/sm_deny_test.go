package sched

import (
	"context"
	"database/sql"
	"encoding/json"
	"slices"
	"testing"

	"github.com/andrewrong/foreman/internal/pipeline/state"
	"github.com/andrewrong/foreman/internal/spec/model"
)

// test:guardrail-deny-does-not-loop (BUG-DENY, found by the random test, D-163,
// fixed by D-170): the guardrail ask no longer offers deny, and a deny that
// still arrives (stale button, API) is handled as drop (H22b, H16). Before the
// fix H22 sent the integrate step back to merge, the same diff hit the same
// guardrail again and the owner was asked again, past the access_denied cap
// (C-02). Sequence: submit; run to merge; guardrail_hit; deny; the requirement
// ends, the merge is not run again and nothing asks again.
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
	sn := w.until(t, "the requirement was dropped", allDropped)
	for i := 0; i < 10; i++ { // the merge must not run again and nothing may ask again
		sn = w.step(t)
	}
	if openAsk(sn) || w.mergeRuns != 1 {
		t.Fatalf("after the owner denied the guardrail: open ask %v, merge runs %d (want none, 1)", openAsk(sn), w.mergeRuns)
	}
}

// allDropped: no step is still live and the integrate step was dropped.
func allDropped(sn smSnap) bool {
	dropped := false
	for _, st := range sn.steps {
		if st.state != "done" && st.state != "dropped" {
			return false
		}
		dropped = dropped || (st.typ == "integrate" && st.state == "dropped")
	}
	return dropped
}

// test:guardrail-ask-options (D-170): the merge guardrail ask offers exactly
// grant (H21), replan (H15) and drop (H16), each with a Chinese label for the
// owner, and no deny.
func TestGuardrailAskOptions(t *testing.T) {
	w := newTestWorld(t)
	if _, err := w.submit(); err != nil {
		t.Fatal(err)
	}
	w.push("merge", evShot(model.Event{Name: model.EventGuardrailHit, Detail: "G-09 internal/workspace/x.go"}, "guardrail"))
	w.until(t, "the merge hit the guardrail and asked", func(sn smSnap) bool { return slices.Contains(askStatuses(sn), "open") })
	var raw string
	err := w.stores.Work.Read(context.Background(), func(tx *sql.Tx) error {
		return tx.QueryRow(`SELECT options FROM asks WHERE status = 'open' AND h_item = 'H6'`).Scan(&raw)
	})
	if err != nil {
		t.Fatal(err)
	}
	var got []struct{ ID, Label string }
	if err := json.Unmarshal([]byte(raw), &got); err != nil {
		t.Fatal(err)
	}
	want := []string{"grant", "replan", "drop"}
	if len(got) != len(want) {
		t.Fatalf("options %+v, want exactly %v", got, want)
	}
	for i, o := range got {
		if o.ID != want[i] {
			t.Errorf("option %d is %q, want %q", i, o.ID, want[i])
		}
		if !hasHan(o.Label) {
			t.Errorf("option %s label %q is not Chinese", o.ID, o.Label)
		}
	}
}

func askStatuses(sn smSnap) []string {
	var out []string
	for _, a := range sn.asks {
		out = append(out, a)
	}
	return out
}

func hasHan(s string) bool {
	for _, r := range s {
		if r >= 0x4e00 && r <= 0x9fff {
			return true
		}
	}
	return false
}
