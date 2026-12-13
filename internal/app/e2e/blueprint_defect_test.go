package e2e

import (
	"testing"

	. "github.com/andrewrong/foreman/internal/app/e2e/kit"
	"github.com/andrewrong/foreman/internal/harness/api"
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
// for in the stage's state (a reviewer's foreman_defect) must not leave the
// exited run running for ever: the run ends and the requirement hands off with
// the reason.
func TestBlueprintUnexpectedEventHandsOff(t *testing.T) {
	t.Parallel()
	q := NewScriptQueue(t)
	q.Push(api.RoleCoder, CoderCommits("implement Sum", OkFiles()))
	q.Push(api.RoleReviewer, DefectScript("reviewer", `"verdict":"approve",`))
	_, a, clk, _ := WorldWith(t, q, 0)
	InsertBlueprintReq(t, a)
	DriveBlueprint(t, a, clk, 120, "handed_off")
	AssertDefectHandoff(t, a, "reviewer")
}
