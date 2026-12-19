package e2e

import (
	"strings"
	"testing"

	. "github.com/andrewrong/foreman/internal/app/e2e/kit"
	"github.com/andrewrong/foreman/internal/harness/api"
	"github.com/andrewrong/foreman/internal/harness/scripted"
)

// TestBlueprintCoderForemanDefectHandsOff (D-289): a coder result that carries
// foreman_defect while the requirement is in coding had no row in the table, so
// the exited run stayed running and every Tick logged "event not applicable"
// (R-optdesk-81). The requirement now hands off, the run ends, and the owner's
// notice and ask carry the session's reason.
func TestBlueprintCoderForemanDefectHandsOff(t *testing.T) {
	t.Parallel()
	q := NewScriptQueue(t)
	q.Push(api.RoleCoder, DefectScript("coder", ""))
	_, a, clk, _ := WorldWith(t, q, 0)
	InsertBlueprintReq(t, a)
	DriveBlueprint(t, a, clk, 40, "handed_off")
	AssertDefectHandoff(t, a, "coder")
}

// TestBlueprintUnexpectedEventHandsOff (D-289): an event the table has no row
// for in the stage's state (a reviewer's spec_conflict) must not leave the
// exited run running for ever: the run ends and the requirement hands off with
// the reason.
func TestBlueprintUnexpectedEventHandsOff(t *testing.T) {
	t.Parallel()
	q := NewScriptQueue(t)
	q.Push(api.RoleCoder, CoderCommits("implement Sum", OkFiles()))
	q.Push(api.RoleReviewer, scripted.Script{Actions: []scripted.Action{
		{Write: &scripted.Write{Path: "$RUN_DIR/result.json", Content: `{"schema_version":1,"run_id":"{{RUN_ID}}","role":"reviewer","status":"spec_conflict","note":"` + DefectReason + `"}`}},
		{Finish: &scripted.Finish{Turns: 1, Input: 50, Output: 5, Text: "done"}},
	}})
	_, a, clk, _ := WorldWith(t, q, 0)
	InsertBlueprintReq(t, a)
	DriveBlueprint(t, a, clk, 120, "handed_off")
	var open int
	Query(t, a, `SELECT count(*) FROM runs WHERE req_id = 'R-m1' AND status IN ('pending', 'running')`, &open)
	if open != 0 {
		t.Errorf("%d runs still open after the hand-off", open)
	}
	var msg string
	Query(t, a, `SELECT message FROM notify_queue WHERE req_id = 'R-m1' AND kind = 'handoff'`, &msg)
	if !strings.Contains(msg, "unexpected event spec_conflict in reviewing") || !strings.Contains(msg, DefectReason) {
		t.Errorf("the hand-off notice lacks the unexpected event and its reason:\n%s", msg)
	}
}

// TestBlueprintReviewerForemanDefectHandsOff (D-534): the live R-optdesk-332
// reviewer ended with foreman_defect (it could not render the design); the
// table had no row in reviewing, so the hand-off said "unexpected event ..."
// and the owner's notice named no foreman defect. B37 hands off as the
// session's foreman defect: the notice and the ask carry that failure name and
// the session's reason.
func TestBlueprintReviewerForemanDefectHandsOff(t *testing.T) {
	t.Parallel()
	q := NewScriptQueue(t)
	q.Push(api.RoleCoder, CoderCommits("implement Sum", OkFiles()))
	q.Push(api.RoleReviewer, DefectScript("reviewer", `"verdict":"approve",`))
	_, a, clk, _ := WorldWith(t, q, 0)
	InsertBlueprintReq(t, a)
	DriveBlueprint(t, a, clk, 120, "handed_off")
	AssertDefectHandoff(t, a, "reviewer")
	var msg, ask, note string
	Query(t, a, `SELECT message FROM notify_queue WHERE req_id = 'R-m1' AND kind = 'handoff'`, &msg)
	Query(t, a, `SELECT what FROM asks WHERE req_id = 'R-m1' AND status = 'open'`, &ask)
	Query(t, a, `SELECT COALESCE(note, '') FROM runs WHERE req_id = 'R-m1' AND role = 'reviewer' ORDER BY length(id) DESC, id DESC LIMIT 1`, &note)
	for what, text := range map[string]string{"notice": msg, "ask": ask} {
		if !strings.Contains(text, "会话报告 foreman 缺陷") || strings.Contains(text, "出现表中没有的事件") || strings.Contains(text, "unexpected event") {
			t.Errorf("the hand-off %s must name the session's foreman defect, not an unexpected event:\n%s", what, text)
		}
	}
	if !strings.Contains(note, DefectReason) {
		t.Errorf("reviewer run note %q lacks the reason", note)
	}
}
