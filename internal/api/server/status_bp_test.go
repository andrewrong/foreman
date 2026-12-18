package server

import (
	"context"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/pipeline/state"
	"github.com/andrewrong/foreman/internal/spec/model"
)

// A blueprint requirement has no steps rows: status shows it by bp.state
// (D-253), and done or dropped ones stay hidden, and a historic legacy row reads
// "legacy (archived)" with no steps expansion (D-262).
func TestStatusBlueprintPhase(t *testing.T) {
	db := newWork(t)
	now := time.Date(2026, 12, 3, 10, 0, 0, 0, time.UTC)
	for id, bp := range map[string]string{
		"R1": "coding", "R2": "handed_off", "R3": "waiting", "R4": "reviewing", "R5": "done", "R6": "dropped", "R7": "rejected",
	} {
		r := model.Requirement{ID: id, Kind: model.KindFeature, Source: model.SourceOwner, Priority: "P1", SpecVersion: 1,
			Spec: model.Spec{Title: "bp " + bp}, Branch: "b", Hold: model.HoldNone, Status: model.StatusSubmitted, Size: "m", Flow: model.FlowBlueprint}
		if err := state.InsertRequirement(context.Background(), db, r); err != nil {
			t.Fatal(err)
		}
		exec(t, db, `UPDATE requirements SET bp = json_object('state', ?) WHERE id = ?`, bp, id)
	}
	addReq(t, db, "R8", "legacy", "submitted", "none", 0)
	addStep(t, db, "R8", 1, "build", "running", "code", "")

	st, err := Collect(context.Background(), db, now, time.UTC)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, r := range st.Requirements {
		got[r.ID] = r.Phase
	}
	want := map[string]string{"R1": "coding", "R2": "handed_off", "R3": "waiting", "R4": "reviewing", "R8": "legacy (archived)"}
	if len(got) != len(want) {
		t.Fatalf("active requirements: %v, want %v", got, want)
	}
	for id, ph := range want {
		if got[id] != ph {
			t.Errorf("%s phase = %q, want %q", id, got[id], ph)
		}
	}
	for _, r := range st.Requirements {
		if r.ID == "R8" && (r.Step != "" || r.State != "" || r.Stage != "") { // D-262: no steps expansion for a historic legacy row
			t.Errorf("legacy row expanded its steps: %+v", r)
		}
	}
}

// TestStatusBlueprintStuckError (D-509): a requirement whose dispatch keeps
// failing with a decide error carries that error in status, so it does not read
// as a plain queued requirement.
func TestStatusBlueprintStuckError(t *testing.T) {
	db := newWork(t)
	r := model.Requirement{ID: "R1", Kind: model.KindFeature, Source: model.SourceOwner, Priority: "P1", SpecVersion: 1,
		Spec: model.Spec{Title: "stuck"}, Branch: "b", Hold: model.HoldNone, Status: model.StatusSubmitted, Size: "m", Flow: model.FlowBlueprint}
	if err := state.InsertRequirement(context.Background(), db, r); err != nil {
		t.Fatal(err)
	}
	exec(t, db, `UPDATE requirements SET bp = json_object('state', 'queued', 'stuck', json_object('error', 'B06: cannot start a repair session', 'count', 8)) WHERE id = 'R1'`)
	st, err := Collect(context.Background(), db, time.Date(2026, 12, 3, 10, 0, 0, 0, time.UTC), time.UTC)
	if err != nil {
		t.Fatal(err)
	}
	if len(st.Requirements) != 1 || st.Requirements[0].Stuck != "B06: cannot start a repair session" || st.Requirements[0].StuckCount != 8 {
		t.Fatalf("requirements %+v, want the stuck error and count", st.Requirements)
	}
}
