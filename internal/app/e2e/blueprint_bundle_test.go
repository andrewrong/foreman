package e2e

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/app"
	"github.com/andrewrong/foreman/internal/app/draft"
	. "github.com/andrewrong/foreman/internal/app/e2e/kit"
	"github.com/andrewrong/foreman/internal/harness/api"
	"github.com/andrewrong/foreman/internal/harness/scripted"
	"github.com/andrewrong/foreman/internal/pipeline/state"
	"github.com/andrewrong/foreman/internal/spec/model"
)

const (
	diffGo  = "package sum\n\nfunc Diff(a, b int) int { return a - b }\n"
	diffTst = "package sum\n\nimport \"testing\"\n\nfunc TestDiff(t *testing.T) {\n\t// covers: A1\n\tif Diff(3, 1) != 2 {\n\t\tt.Fatal(\"bad Diff\")\n\t}\n}\n"
)

// insertBundleAs stores a two-part bundle the way the inbox does (D-593): the
// spec top level is part one, Parts lists both.
func insertBundleAs(t *testing.T, a *app.App, id string) {
	t.Helper()
	acc := func(ears string) []model.Acceptance {
		return []model.Acceptance{{ID: "A1", EARS: ears, Verify: model.VerifyTest, VerifyDetail: "go test ./...", SandboxOK: true}}
	}
	one := model.Spec{Title: "add Sum", Goal: "Sum adds two ints", Change: []string{"sum.go"}, Outcome: acc("When Sum(1,2) is called the system shall return 3")}
	two := model.Spec{Title: "add Diff", Goal: "Diff subtracts two ints", Change: []string{"diff.go"}, Outcome: acc("When Diff(3,1) is called the system shall return 2")}
	top := one
	top.Parts = []model.Spec{one, two}
	req := model.Requirement{ID: id, Kind: model.KindFeature, Source: model.SourceOwner, Priority: model.P2, Flow: model.FlowBlueprint,
		SpecVersion: 1, Branch: "foreman/" + id, Hold: model.HoldNone, Status: model.StatusSubmitted, Size: model.SizeS, Spec: top}
	if err := state.InsertRequirement(context.Background(), a.Stores.Work, req); err != nil {
		t.Fatal(err)
	}
}

// TestBundleBuildsPartsInOrderOnOneBranch runs a two-part bundle through the
// real wiring (D-593): part one is coded, checked and reviewed, then part two
// starts on the same branch in a new session with its own brief and a review
// that shows only its own diff; one pull request carries both and is merged
// once, after the last part.
func TestBundleBuildsPartsInOrderOnOneBranch(t *testing.T) {
	t.Parallel()
	q := NewScriptQueue(t)
	q.Push(api.RoleCoder, CoderCommits("implement Sum", OkFiles()))
	q.Push(api.RoleReviewer, ReviewerSays("approve", "sum.go", 3))
	second := CoderCommits("implement Diff", map[string]string{"diff.go": diffGo, "diff_test.go": diffTst})
	second.NeedFresh = true // part two is a session of its own
	q.Push(api.RoleCoder, second)
	q.Push(api.RoleReviewer, ReviewerSays("approve", "diff.go", 3))
	f, a, clk, _ := WorldWith(t, q, 0)
	insertBundleAs(t, a, ReqID)
	contexts := map[string]string{}
	DriveBlueprint(t, a, clk, 300, "done", CollectContexts(f, contexts))

	var coders, reviewers, prs int
	Query(t, a, `SELECT sum(role = 'coder'), sum(role = 'reviewer') FROM runs WHERE req_id = 'R-m1' AND step_id IS NULL`, &coders, &reviewers)
	Query(t, a, `SELECT count(*) FROM pull_requests WHERE req_id = 'R-m1' AND state = 'merged'`, &prs)
	if coders != 2 || reviewers != 2 || prs != 1 {
		t.Fatalf("coder runs %d reviewer runs %d merged PRs %d, want 2, 2, 1", coders, reviewers, prs)
	}
	if n, _ := f.Git.Line(context.Background(), f.Remote, "rev-list", "--count", "refs/heads/main..refs/heads/foreman/"+ReqID); strings.TrimSpace(n) != "2" {
		t.Errorf("requirement branch has %s commits beyond main, want 2 (one per part, one branch)", n)
	}
	var idx int
	var title string
	Query(t, a, `SELECT json_extract(bp, '$.part_idx'), json_extract(spec, '$.title') FROM requirements WHERE id = 'R-m1'`, &idx, &title)
	if idx != 1 || title != "add Diff" {
		t.Errorf("part_idx %d title %q, want 1 and the second part", idx, title)
	}
	var sawTwo, sawOneInTwo bool
	for _, c := range contexts {
		if strings.Contains(c, "Diff subtracts two ints") {
			sawTwo = true
			if strings.Contains(c, "Sum adds two ints") {
				sawOneInTwo = true
			}
		}
	}
	if !sawTwo || sawOneInTwo {
		t.Errorf("part two's coder and reviewer must be briefed with part two only (saw part two %v, part one mixed in %v)", sawTwo, sawOneInTwo)
	}
	var sawDiffOfTwo bool
	for _, c := range contexts {
		// D-632: part two's reviewer is shown part two's change list only.
		if strings.Contains(c, "(reviewer)") && strings.Contains(c, "Diff subtracts two ints") &&
			(!strings.Contains(c, "Change:\n- diff.go\n") || strings.Contains(c, "- sum.go\n")) {
			t.Errorf("part two's reviewer context has the wrong change list:\n%s", c)
		}
		if i := strings.Index(c, "Diff since last review"); i >= 0 && strings.Contains(c[i:], "diff.go") {
			sawDiffOfTwo = true
			if strings.Contains(c[i:], "sum.go") {
				t.Errorf("part two's review diff must start where part one ended, but it shows part one's sum.go")
			}
		}
	}
	if !sawDiffOfTwo {
		t.Errorf("no reviewer context carried part two's diff since the last review")
	}
}

// specConflict is a part-two coder that reports a spec conflict in a session
// of its own.
func specConflict(note string) scripted.Script {
	sc := scripted.Script{Actions: []scripted.Action{
		{Write: &scripted.Write{Path: "$RUN_DIR/result.json", Content: `{"schema_version":1,"run_id":"{{RUN_ID}}","role":"coder","status":"spec_conflict","note":"` + note + `"}`}},
		{Finish: &scripted.Finish{Turns: 1, Input: 10, Output: 5, Text: "conflict"}},
	}}
	sc.NeedFresh = true
	return sc
}

// bundleDraftJSON is an inbox bundle of one part that adds one function,
// resubmitted for R-p-1; its acceptance is a command only the revised text has.
const hbID = "R-p-1"

func bundleDraftJSON(t *testing.T, title, file string) []byte {
	t.Helper()
	parts := []any{
		map[string]any{"size": "s", "kind": "behavior", "layers": []string{"compute"}, "est_lines": 50,
			"spec": map[string]any{"title": title, "goal": title + " works", "current": []any{}, "change": []any{file},
				"outcome": []any{map[string]any{"id": "A1", "ears": revisedEARS, "verify": "command", "verify_detail": "test -f revised.txt", "sandbox_ok": true}}},
			"single_step": map[string]any{"goal": title, "acceptance": []any{"A1"}, "touches": []any{file}}},
	}
	raw, err := json.Marshal(map[string]any{"schema_version": 1, "req_id": hbID, "ready": true, "parts": parts})
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

const revisedEARS = "当调用 Diff(5, 2) 时，系统应当返回 3"

// checkRevisedSessions reads the context of every session started after the
// resubmit: coder, reviewer and check work from the corrected acceptance only.
func checkRevisedSessions(t *testing.T, before, all map[string]string) {
	t.Helper()
	var coder, reviewer, failure bool
	for run, c := range all {
		if _, old := before[run]; old {
			continue
		}
		for _, stale := range []string{"stale finding against the old acceptance", "Diff(3,1)", "retry hint"} {
			if strings.Contains(c, stale) {
				t.Errorf("a session after the resubmit still sees %q:\n%s", stale, c)
			}
		}
		if strings.Contains(c, revisedEARS) {
			isReviewer := strings.Contains(c, "(reviewer)")
			reviewer, coder = reviewer || isReviewer, coder || !isReviewer
		}
		failure = failure || strings.Contains(c, "test -f revised.txt")
	}
	if !coder || !reviewer || !failure {
		t.Errorf("after the resubmit: coder briefed %v, reviewer briefed %v, check ran the new command %v", coder, reviewer, failure)
	}
}

// TestBundleHandedBackPartIsRevisedAndResumes drives D-593 5 and D-713 through
// the real wiring: part two's review uses up its repair rounds, the bundle is
// handed off, the window resubmits the remaining parts under the same req_id
// through the inbox; coder, reviewer and check work from the corrected
// acceptance with fresh repair rounds, part one's commit stays, the owner's
// question is closed and one pull request merges after the last part.
func TestBundleHandedBackPartIsRevisedAndResumes(t *testing.T) {
	t.Parallel()
	q := NewScriptQueue(t)
	q.Push(api.RoleCoder, CoderCommits("implement Sum", OkFiles()))
	q.Push(api.RoleReviewer, ReviewerSays("approve", "sum.go", 3))
	q.Push(api.RoleCoder, CoderCommits("implement Diff", map[string]string{"diff.go": diffGo, "diff_test.go": diffTst}))
	q.Push(api.RoleReviewer, ReviewerSays("changes", "diff.go", 3, "stale finding against the old acceptance"))
	q.Push(api.RoleCoder, CoderCommits("implement revised Diff", map[string]string{"note.txt": "n\n"}))
	q.Push(api.RoleCoder, CoderCommits("add the revised marker", map[string]string{"revised.txt": "r\n"}))
	q.Push(api.RoleReviewer, ReviewerSays("approve", "diff.go", 3))
	f, a, clk, cfg := WorldWith(t, q, 0)
	insertBundleAs(t, a, hbID)
	SqlExec(t, a, `UPDATE requirements SET guidance = 'retry hint of part one', guidance_at = '2000-01-01T00:00:00Z' WHERE id = 'R-p-1'`)
	before := map[string]string{}
	capped := false
	DriveBlueprintReq(t, a, clk, hbID, 300, "handed_off", CollectContexts(f, before), func() {
		var idx int
		Query(t, a, `SELECT COALESCE(json_extract(bp, '$.part_idx'), 0) FROM requirements WHERE id = 'R-p-1'`, &idx)
		if idx == 1 && !capped { // part two's repair rounds are used up before its review
			capped = true
			SqlExec(t, a, `UPDATE requirements SET bp = json_set(bp, '$.repair_rounds', 2), guidance = 'retry hint of part two', guidance_at = '2000-01-02T00:00:00Z' WHERE id = 'R-p-1'`)
		}
	})
	for _, c := range before {
		if strings.Contains(c, "Diff subtracts two ints") && strings.Contains(c, "retry hint of part one") {
			t.Errorf("part one's guidance reached part two:\n%s", c)
		}
	}
	var class, askID string
	Query(t, a, `SELECT json_extract(bp, '$.handoff_class') || '/' || json_extract(bp, '$.handoff_from') FROM requirements WHERE id = 'R-p-1'`, &class)
	if class != "owner/reviewing" {
		t.Fatalf("handed off as %q, want owner/reviewing", class)
	}
	Query(t, a, `SELECT id FROM asks WHERE req_id = 'R-p-1' AND status = 'open'`, &askID)

	if _, err := draft.DeliverWithFiles(cfg.Home, hbID, bundleDraftJSON(t, "revised Diff", "diff.go"), nil); err != nil {
		t.Fatal(err)
	}
	all := map[string]string{}
	DriveBlueprintReq(t, a, clk, hbID, 300, "done", CollectContexts(f, all))

	checkRevisedSessions(t, before, all)
	var total, idx, rounds int
	var title string
	Query(t, a, `SELECT json_extract(bp, '$.parts_total'), json_extract(bp, '$.part_idx'), json_extract(bp, '$.repair_rounds'), json_extract(spec, '$.title') FROM requirements WHERE id = 'R-p-1'`, &total, &idx, &rounds, &title)
	if total != 2 || idx != 1 || rounds != 1 || title != "revised Diff" {
		t.Errorf("parts_total %d part_idx %d repair_rounds %d title %q, want 2, 1, 1 and the revised part", total, idx, rounds, title)
	}
	if err := a.Sched.Drafts().Blueprint().OwnerAnswer(context.Background(), hbID, askID, "drop"); err == nil {
		t.Error("a late answer to the closed ask was accepted")
	}
	// One squashed commit per approved part: part two's rejected and repair
	// commits fold into the revised part's one.
	count, err := f.Git.Line(context.Background(), f.Remote, "rev-list", "--count", "refs/heads/main..refs/heads/foreman/"+hbID)
	if err != nil || strings.TrimSpace(count) != "2" {
		t.Errorf("branch has %q commits beyond main (%v), want 2: part one kept, the revised part on top", count, err)
	}
	if _, err := f.Git.Run(context.Background(), f.Remote, "cat-file", "-e", "refs/heads/foreman/"+hbID+":sum.go"); err != nil {
		t.Errorf("part one's work is gone from the branch: %v", err)
	}
	var prs int
	Query(t, a, `SELECT count(*) FROM pull_requests WHERE req_id = 'R-p-1' AND state = 'merged'`, &prs)
	if prs != 1 {
		t.Errorf("merged pull requests = %d, want 1", prs)
	}
}

// TestBundleOwnerDropStopsAll drives D-593 6: part two cannot be done and the
// owner drops the requirement. The whole bundle ends dropped, no pull request
// exists or is merged and nothing reaches main. Development is over (D-598):
// the session repository is released and nothing is kept anywhere.
func TestBundleOwnerDropStopsAll(t *testing.T) {
	t.Parallel()
	q := NewScriptQueue(t)
	q.Push(api.RoleCoder, CoderCommits("implement Sum", OkFiles()))
	q.Push(api.RoleReviewer, ReviewerSays("approve", "sum.go", 3))
	q.Push(api.RoleCoder, specConflict("part two cannot be done"))
	f, a, clk, cfg := WorldWith(t, q, 0)
	insertBundleAs(t, a, hbID)
	mainOut, _ := f.Git.Line(context.Background(), f.Remote, "rev-parse", "refs/heads/main")
	mainBefore := strings.TrimSpace(mainOut)
	DriveBlueprintReq(t, a, clk, hbID, 300, "handed_off")
	if err := a.Sched.Drafts().Blueprint().Cancel(context.Background(), hbID); err != nil {
		t.Fatal(err)
	}
	DriveBlueprintReq(t, a, clk, hbID, 20, "dropped")
	for range 5 { // let the reconciler's cleanup pass run
		clk.Advance(5 * time.Second)
		if _, err := a.Sched.Tick(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	var prs int
	Query(t, a, `SELECT count(*) FROM pull_requests WHERE req_id = 'R-p-1'`, &prs)
	if prs != 0 {
		t.Errorf("pull requests of a dropped bundle = %d, want none", prs)
	}
	if after, _ := f.Git.Line(context.Background(), f.Remote, "rev-parse", "refs/heads/main"); strings.TrimSpace(after) != mainBefore {
		t.Errorf("main moved from %s to %s: nothing of a dropped bundle may be merged", mainBefore, after)
	}
	var repoState string
	Query(t, a, `SELECT session_repo_state FROM requirements WHERE id = 'R-p-1'`, &repoState)
	if repoState != "released" {
		t.Errorf("session repo state of a dropped bundle = %q, want released", repoState)
	}
	keep := filepath.Join(cfg.Home, "projects", cfg.Project, "dropped.git")
	if _, err := os.Stat(keep); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("dropped.git exists (%v): a dropped bundle keeps nothing", err)
	}
	if out, _ := f.Git.Run(context.Background(), f.Remote, "branch", "--list", "dropped/*"); strings.TrimSpace(out) != "" {
		t.Errorf("a dropped/* branch reached the remote: %s", out)
	}
}
