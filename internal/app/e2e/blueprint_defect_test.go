package e2e

import (
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/app"
	. "github.com/andrewrong/foreman/internal/app/e2e/kit"
	"github.com/andrewrong/foreman/internal/harness/api"
	"github.com/andrewrong/foreman/internal/harness/scripted"
)

const defectReason = "A1 verify command cannot pass as written"

// defectScript is a session that ends with status ok and a foreman_defect (the
// result of the live R-optdesk-81 coder).
func defectScript(role, extra string) scripted.Script {
	return scripted.Script{Actions: []scripted.Action{
		{Write: &scripted.Write{Path: "$RUN_DIR/result.json", Content: `{"schema_version":1,"run_id":"{{RUN_ID}}","role":"` + role + `","status":"ok",` + extra +
			`"foreman_defect":{"reason":"` + defectReason + `","evidence":"go test exits 1 before any test runs"}}`}},
		{Finish: &scripted.Finish{Turns: 1, Input: 50, Output: 5, Text: "done"}},
	}}
}

// assertDefectHandoff checks what the owner and the run record get: the run of
// role ended (not running for ever), the notice and the open ask carry the
// session's reason.
func assertDefectHandoff(t *testing.T, a *app.App, role string) {
	t.Helper()
	var open int
	Query(t, a, `SELECT count(*) FROM runs WHERE req_id = 'R-m1' AND status IN ('pending', 'running')`, &open)
	if open != 0 {
		t.Errorf("%d runs still open after the hand-off", open)
	}
	var outcome, note string
	Query(t, a, `SELECT COALESCE(outcome, ''), COALESCE(note, '') FROM runs WHERE req_id = 'R-m1' AND role = '`+role+`' ORDER BY length(id) DESC, id DESC LIMIT 1`, &outcome, &note)
	if outcome == "" || !strings.Contains(note, defectReason) {
		t.Errorf("%s run outcome %q note %q: want it ended with the reason", role, outcome, note)
	}
	var msg, ask string
	Query(t, a, `SELECT message FROM notify_queue WHERE req_id = 'R-m1' AND kind = 'handoff'`, &msg)
	Query(t, a, `SELECT what FROM asks WHERE req_id = 'R-m1' AND status = 'open'`, &ask)
	for what, text := range map[string]string{"notice": msg, "ask": ask} {
		if !strings.Contains(text, defectReason) {
			t.Errorf("the hand-off %s lacks the reason %q:\n%s", what, defectReason, text)
		}
	}
}

// TestBlueprintCoderForemanDefectHandsOff (D-289): a coder result that carries
// foreman_defect while the requirement is in coding had no row in the table, so
// the exited run stayed running and every Tick logged "event not applicable"
// (R-optdesk-81). The requirement now hands off, the run ends, and the owner's
// notice and ask carry the session's reason.
func TestBlueprintCoderForemanDefectHandsOff(t *testing.T) {
	t.Parallel()
	q := NewScriptQueue(t)
	q.Push(api.RoleCoder, defectScript("coder", ""))
	_, a, clk, _ := worldWith(t, q, 0)
	insertBlueprintReq(t, a)
	driveBlueprint(t, a, clk, 40, "handed_off")
	assertDefectHandoff(t, a, "coder")
}

// TestBlueprintUnexpectedEventHandsOff (D-289): an event the table has no row
// for in the stage's state (a reviewer's foreman_defect) must not leave the
// exited run running for ever: the run ends and the requirement hands off with
// the reason.
func TestBlueprintUnexpectedEventHandsOff(t *testing.T) {
	t.Parallel()
	q := NewScriptQueue(t)
	q.Push(api.RoleCoder, CoderCommits("implement Sum", OkFiles()))
	q.Push(api.RoleReviewer, defectScript("reviewer", `"verdict":"approve",`))
	_, a, clk, _ := worldWith(t, q, 0)
	insertBlueprintReq(t, a)
	driveBlueprint(t, a, clk, 120, "handed_off")
	assertDefectHandoff(t, a, "reviewer")
}
