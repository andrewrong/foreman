package e2e

import (
	"github.com/andrewrong/foreman/internal/app"
	"github.com/andrewrong/foreman/internal/clock"
	"strings"
	"testing"

	. "github.com/andrewrong/foreman/internal/app/e2e/kit"
	"github.com/andrewrong/foreman/internal/harness/api"
	"github.com/andrewrong/foreman/internal/harness/scripted"
	"github.com/andrewrong/foreman/internal/pipeline/state"
	"github.com/andrewrong/foreman/internal/spec/model"
)

// staleWorld is a requirement after a merged prerequisite R-pre-9 whose first
// coder reports the spec conflict note; the second coder commits Sum.
func staleWorld(t *testing.T, note string) (*app.App, *clock.Fake, map[string]string, func(want string)) {
	t.Helper()
	q := NewScriptQueue(t)
	q.Push(api.RoleCoder, scripted.Script{Actions: []scripted.Action{
		{Write: &scripted.Write{Path: "$RUN_DIR/result.json", Content: `{"schema_version":1,"run_id":"{{RUN_ID}}","role":"coder","status":"spec_conflict","note":"` + note + `"}`}},
		{Finish: &scripted.Finish{Turns: 1, Input: 10, Output: 5, Text: "conflict"}},
	}})
	q.Push(api.RoleCoder, CoderCommits("implement Sum", map[string]string{"sum.go": SumGo, "sum_test.go": SumTst}))
	f, a, clk, _ := WorldWith(t, q, 0)
	InsertBlueprintReq(t, a)
	pre := model.Requirement{ID: "R-pre-9", Kind: model.KindFeature, Source: model.SourceOwner, Priority: model.P2, Flow: model.FlowBlueprint,
		SpecVersion: 1, Branch: "foreman/R-pre-9", Hold: model.HoldNone, Status: model.StatusSubmitted, Size: model.SizeS,
		Spec: model.Spec{Title: "the prerequisite", Goal: "g", Change: []string{"a.go"},
			Outcome: []model.Acceptance{{ID: "A1", EARS: "When x the system shall y", Verify: model.VerifyTest, VerifyDetail: "go test ./...", SandboxOK: true}}}}
	if err := state.InsertRequirement(t.Context(), a.Stores.Work, pre); err != nil {
		t.Fatal(err)
	}
	SqlExec(t, a, `INSERT INTO pull_requests (req_id, head_branch, state) VALUES ('R-pre-9', 'b', 'merged')`)
	SqlExec(t, a, `INSERT INTO req_live (req_id, project, merged_at, merge_sha) VALUES ('R-pre-9', 'p', '2026-12-18T01:36:39Z', 'c535d8d4')`)
	SqlExec(t, a, `UPDATE requirements SET after = '[{"req":"R-pre-9","until":"merged"}]' WHERE id = 'R-m1'`)
	contexts := map[string]string{}
	return a, clk, contexts, func(want string) { DriveBlueprint(t, a, clk, 300, want, CollectContexts(f, contexts)) }
}

// test:e2e-spec-conflict-over-merged-prerequisite-resumes (D-512): the requirement
// comes after a prerequisite that merged, the first coder cannot find the id in
// the git log and reports a spec conflict naming it (R-optdesk-293 over
// R-optdesk-299). Foreman continues the requirement itself, with no ask for the
// owner; the second coder's context.md lists the prerequisite as merged and the
// requirement reaches done.
func TestE2eSpecConflictOverMergedPrerequisiteResumes(t *testing.T) {
	t.Parallel()
	a, _, contexts, drive := staleWorld(t, "R-pre-9 is not in the git history of this branch, so I made no changes. Rerun after R-pre-9 merges.")
	drive("done")
	var asks int
	Query(t, a, `SELECT count(*) FROM asks WHERE req_id = 'R-m1' AND status = 'open'`, &asks)
	if asks != 0 {
		t.Errorf("%d open asks for the owner; the stale conflict should heal without one", asks)
	}
	md := lastCoderContext(t, a, contexts)
	pr := Sections(md)["Prerequisites"]
	if !strings.Contains(pr, "R-pre-9") || !strings.Contains(pr, "c535d8d4") {
		t.Errorf("the second coder's context lacks the merged prerequisite:\n%s", md)
	}
}

// test:e2e-spec-conflict-real-stays-handoff (D-512): a spec conflict that does
// not name a merged prerequisite is a hand-off with an ask for the owner.
func TestE2eSpecConflictRealStaysHandoff(t *testing.T) {
	t.Parallel()
	a, _, _, drive := staleWorld(t, "the spec says Sum returns int64 but the caller needs a float")
	drive("handed_off")
	var asks int
	Query(t, a, `SELECT count(*) FROM asks WHERE req_id = 'R-m1' AND status = 'open'`, &asks)
	if asks != 1 {
		t.Errorf("%d open asks, want the owner's one", asks)
	}
}
