package blueprint

import (
	"encoding/json"
	"slices"
	"testing"
)

// stuckBP is the stored machine of a requirement that sat queued with
// next_session=repair and no session (D-509), as read from the live database.
const stuckBP = `{"state":"queued","resume_stage":"queued","next_session":"repair","repair_rounds":1,"turns":0,"turn_ceiling":100,"cost_cap":5,"handoff_from":"waiting","branch":"foreman/R-optdesk-293","pending":["checking","reviewing","ci_wait","merging"],"due_at":"2026-12-18T04:23:36.437509000Z","entered_at":"2026-12-17T18:23:20.763769000Z"}`

// TestBlueprintQueuedRepairWithoutSessionStartsFresh (D-509): a stored repair
// with no session behind it falls back to a first coder session, not an error
// that repeats every tick.
func TestBlueprintQueuedRepairWithoutSessionStartsFresh(t *testing.T) {
	t.Parallel()
	var m Machine
	if err := json.Unmarshal([]byte(stuckBP), &m); err != nil {
		t.Fatal(err)
	}
	d := mustDecide(t, m, dispatchEv("R-optdesk-293-s1"))
	if d.To != Coding || d.Mode != "initial" || d.Session != "R-optdesk-293-s1" || !slices.Equal(d.Machine.SessionIDs, []string{"R-optdesk-293-s1"}) {
		t.Fatalf("dispatch: to %s mode %q session %q sessions %v, want a first coder session", d.To, d.Mode, d.Session, d.Machine.SessionIDs)
	}
	if !slices.Contains(d.Effects, "create_run:coder(mode=next_session)") || d.Machine.FreshRepair {
		t.Errorf("effects %v fresh_repair %v", d.Effects, d.Machine.FreshRepair)
	}
}

// TestBlueprintContinueWithoutSessionStartsCoder (D-509): a requirement that was
// handed off from waiting never had a session; the owner's continue sends it to
// a first coder session whatever the branch head did, never to a repair.
func TestBlueprintContinueWithoutSessionStartsCoder(t *testing.T) {
	t.Parallel()
	for _, head := range []string{"", "h-moved"} {
		m := New()
		m.State, m.Branch, m.HandoffFrom, m.HandoffHead = HandedOff, "br", Waiting, ""
		out := mustDecide(t, m, Event{Name: "owner_continue", Head: head})
		if out.To != Queued || out.RowID != "B102" || out.Machine.NextSession == "repair" {
			t.Fatalf("head %q: row %s to %s next %q, want B102 queued without repair", head, out.RowID, out.To, out.Machine.NextSession)
		}
		d := mustDecide(t, out.Machine, dispatchEv("R-1-s1"))
		if d.To != Coding || d.Mode != "initial" || len(d.Machine.SessionIDs) != 1 {
			t.Errorf("head %q: dispatch to %s mode %q sessions %v, want a first coder session", head, d.To, d.Mode, d.Machine.SessionIDs)
		}
	}
}
