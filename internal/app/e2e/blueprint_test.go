package e2e

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/app"
	. "github.com/andrewrong/foreman/internal/app/e2e/kit"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/pipeline/state"
	"github.com/andrewrong/foreman/internal/spec/model"
)

// TestBlueprintSingleSessionToMerge runs one blueprint requirement from the drafted
// state to a merged pull request with the real wiring: Tick -> bpexec -> the
// scripted coder, the real L0 check, the scripted reviewer, the fake GitHub's
// CI and merge. Nothing here is a step: the requirement has none.
func TestBlueprintSingleSessionToMerge(t *testing.T) {
	t.Parallel()
	f := NewFixture(t)
	ctx := context.Background()
	clk := clock.NewFake(time.Unix(1_800_000_000, 0))
	_, ghURL := NewFakeGitHub(t, func(branch string) string { return f.RemoteSHA("refs/heads/" + branch) })
	a, err := app.Compose(ctx, f.Config(clk, ghURL, func(string, state.Event, state.Outcome) {}))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.Close() })
	req := model.Requirement{ID: ReqID, Kind: model.KindFeature, Source: model.SourceOwner, Priority: model.P2, Flow: model.FlowBlueprint,
		SpecVersion: 1, Branch: "foreman/" + ReqID, Hold: model.HoldNone, Status: model.StatusDraft, Size: model.SizeS,
		Spec: model.Spec{Title: "add Sum", Goal: "Sum adds two ints", Change: []string{"sum.go"},
			Outcome: []model.Acceptance{{ID: "A1", EARS: "When Sum(1,2) is called the system shall return 3",
				Verify: model.VerifyTest, VerifyDetail: "go test ./...", SandboxOK: true}}}}
	if err := state.InsertRequirement(ctx, a.Stores.Work, req); err != nil {
		t.Fatal(err)
	}

	var bpState string
	for tick := 1; tick <= 120 && bpState != "done"; tick++ {
		clk.Advance(5 * time.Second)
		if _, err := a.Sched.Tick(ctx); err != nil {
			t.Fatalf("tick %d: %v", tick, err)
		}
		a.Sched.WaitSessions()
		Query(t, a, `SELECT COALESCE(json_extract(bp, '$.state'), 'drafted') FROM requirements WHERE id = 'R-m1'`, &bpState)
	}
	if bpState != "done" {
		t.Fatalf("blueprint state %q after 120 ticks, want done", bpState)
	}
	var roles string
	Query(t, a, `SELECT group_concat(role, ' ') FROM (SELECT role FROM runs WHERE req_id = 'R-m1' AND status = 'ended' AND step_id IS NULL ORDER BY length(id), id)`, &roles)
	if roles != "coder check reviewer ci_watch merge" {
		t.Errorf("ended runs %q, want coder check reviewer ci_watch merge", roles)
	}
	var prState string
	var n int
	Query(t, a, `SELECT state, number FROM pull_requests WHERE req_id = 'R-m1'`, &prState, &n)
	if prState != "merged" || n != 7 {
		t.Errorf("pull request: state %s number %d, want merged 7", prState, n)
	}
	if commits, _ := f.Git.Line(ctx, f.Remote, "rev-list", "--count", "refs/heads/main..refs/heads/foreman/"+ReqID); strings.TrimSpace(commits) != "1" {
		t.Errorf("requirement branch has %s commits beyond main, want 1", commits)
	}
}
