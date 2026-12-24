package e2e

import (
	"context"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/app"
	. "github.com/andrewrong/foreman/internal/app/e2e/kit"
	"github.com/andrewrong/foreman/internal/harness/api"
	"github.com/andrewrong/foreman/internal/pipeline/state"
	"github.com/andrewrong/foreman/internal/spec/model"
)

const (
	diffGo  = "package sum\n\nfunc Diff(a, b int) int { return a - b }\n"
	diffTst = "package sum\n\nimport \"testing\"\n\nfunc TestDiff(t *testing.T) {\n\t// covers: A1\n\tif Diff(3, 1) != 2 {\n\t\tt.Fatal(\"bad Diff\")\n\t}\n}\n"
)

// insertBundle stores a two-part bundle the way the inbox does (D-593): the
// spec top level is part one, Parts lists both.
func insertBundle(t *testing.T, a *app.App) {
	t.Helper()
	acc := func(ears string) []model.Acceptance {
		return []model.Acceptance{{ID: "A1", EARS: ears, Verify: model.VerifyTest, VerifyDetail: "go test ./...", SandboxOK: true}}
	}
	one := model.Spec{Title: "add Sum", Goal: "Sum adds two ints", Change: []string{"sum.go"}, Outcome: acc("When Sum(1,2) is called the system shall return 3")}
	two := model.Spec{Title: "add Diff", Goal: "Diff subtracts two ints", Change: []string{"diff.go"}, Outcome: acc("When Diff(3,1) is called the system shall return 2")}
	top := one
	top.Parts = []model.Spec{one, two}
	req := model.Requirement{ID: ReqID, Kind: model.KindFeature, Source: model.SourceOwner, Priority: model.P2, Flow: model.FlowBlueprint,
		SpecVersion: 1, Branch: "foreman/" + ReqID, Hold: model.HoldNone, Status: model.StatusSubmitted, Size: model.SizeS, Spec: top}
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
	insertBundle(t, a)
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
