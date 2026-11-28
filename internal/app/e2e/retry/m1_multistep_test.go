package retry

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/app"
	. "github.com/andrewrong/foreman/internal/app/e2e/kit"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/harness/scripted"
	"github.com/andrewrong/foreman/internal/pipeline/state"
	"github.com/andrewrong/foreman/internal/spec/model"
)

const step3 = ReqID + "/S3"

// seedMulti inserts a size-m requirement the way a planner would: two work
// steps (S2 depends on S1) and the integrate step depending on both.
func seedMulti(t *testing.T, app *app.App, clk clock.Clock) {
	t.Helper()
	ctx := context.Background()
	req := model.Requirement{ID: ReqID, Kind: model.KindFeature, Source: model.SourceOwner, Priority: model.P2,
		SpecVersion: 1, Branch: "foreman/" + ReqID, Hold: model.HoldNone, Status: model.StatusSubmitted, Size: model.SizeM,
		Spec: model.Spec{Title: "add Sum", Goal: "Sum adds two ints", Change: []string{"sum.go"},
			Outcome: []model.Acceptance{
				{ID: "A1", EARS: "When Sum(1,2) is called the system shall return 3", Verify: model.VerifyTest, VerifyDetail: "go test ./...", SandboxOK: true},
				{ID: "A2", EARS: "The package shall carry a package comment", Verify: model.VerifyTest, VerifyDetail: "go test ./...", SandboxOK: true}}}}
	if err := state.InsertRequirement(ctx, app.Stores.Work, req); err != nil {
		t.Fatal(err)
	}
	for _, s := range []model.Step{
		{ReqID: ReqID, Type: model.StepBuild, Goal: "implement Sum", Acceptance: []string{"A1"}, Touches: []string{"root"}},
		{ReqID: ReqID, Type: model.StepBuild, Goal: "document and rename", Acceptance: []string{"A2"}, Touches: []string{"root"}, DependsOn: []string{Step1}},
		{ReqID: ReqID, Type: model.StepIntegrate, Goal: "integrate " + ReqID, Acceptance: []string{"A1", "A2"}, Touches: []string{"root"},
			DependsOn: []string{Step1, Step2}},
	} {
		if err := state.InsertStep(ctx, app.Stores.Work, clk, s); err != nil {
			t.Fatal(err)
		}
	}
}

// secondStep is S2's coder: it fails (git exits non-zero, the session ends
// without a result) unless S1's file and the file pushed to the default branch
// meanwhile are in its session repo; then it renames S1's file, so S2's change
// is built on S1's.
func secondStep() scripted.Script {
	acts := []scripted.Action{
		{Git: []string{"cat-file", "-e", "HEAD:sum.go"}},   // step 1's file
		{Git: []string{"cat-file", "-e", "HEAD:base.txt"}}, // the default branch moved while S1 was reviewed
		{Git: []string{"mv", "sum.go", "add.go"}},
		{Write: &scripted.Write{Path: "doc.go", Content: "// Package sum adds ints.\npackage sum\n"}},
	}
	rest := CoderFor("document and rename", nil, "A2").Actions
	return scripted.Script{Actions: append(acts, rest...)}
}

// A requirement with two dependent work steps and the integrate step, driven
// through Scheduler.Tick: S2 waits for S1 (S02, S10), its session repo has
// what S1 merged back (the squash commit rebased on the moved default branch,
// so the session was refreshed), the integrate step takes the many-step path
// (S30, review S06/S43, merge) and its review reads the whole requirement diff.
func TestM1MultiStepRequirement(t *testing.T) {
	t.Parallel()
	s := NewScenarioSeeded(t, seedMulti)
	s.Q.Push("coder", CoderCommits("implement Sum", OkFiles()))
	s.Q.Push("coder", secondStep())

	s.AtStep(Step1, "queued", "review", "", 40)
	s.F.PushMain(map[string]string{"base.txt": "moved\n"}, "owner change")
	s.AtStep(Step1, "done", "review", "", 20)
	if st, _, why := s.StepPos(Step2); st == "running" || st == "done" {
		t.Errorf("S2 is %s/%s the Tick S1 finished: it must come through S10 first", st, why)
	}
	// The merge-back refreshed the session repo: its head is the requirement
	// branch tip, which now contains the default branch's new commit.
	tip, err := s.App.Integ.BranchSHA(context.Background(), ReqID)
	if err != nil {
		t.Fatal(err)
	}
	if got := s.SessionHead(); got != tip {
		t.Errorf("session head %s after S1's merge-back, want the requirement tip %s", got, tip)
	}

	s.Finish()
	s.WantRows("S04", "S40", "S05", "S41", "S06", "S42", "S10", "S04", "S40", "S05", "S41", "S06", "S42",
		"S10", "S07", "S30", "S06", "S43", "S08", "S44")
	if s.Count("S29") != 0 || s.Count("S50") != 0 || s.Count("S75") != 0 || s.Count("S71") != 0 {
		t.Errorf("rows %v: single-step path, retry or infra in a clean multi-step run", s.Rows)
	}

	// Order and dependencies, by step.
	at := func(entry string, from int) int {
		i := slices.Index(s.Trace[from:], entry)
		if i < 0 {
			t.Fatalf("%q not in trace after %d: %v", entry, from, s.Trace)
		}
		return from + i
	}
	s1Done := at(Step1+" S42", 0)
	s2Waited := at(Step2+" S02", 0)
	s2Ready := at(Step2+" S10", 0)
	s2Start := at(Step2+" S04", 0)
	s2Done := at(Step2+" S42", 0)
	s3Ready := at(step3+" S10", 0)
	if !(s2Waited < s1Done && s1Done < s2Ready && s2Ready < s2Start && s2Start < s2Done && s2Done < s3Ready) {
		t.Errorf("order wrong: S2 waited %d, S1 done %d, S2 ready %d, S2 started %d, S2 done %d, S3 ready %d; trace %v",
			s2Waited, s1Done, s2Ready, s2Start, s2Done, s3Ready, s.Trace)
	}
	if n := slices.Index(s.Trace, step3+" S07"); n < s3Ready {
		t.Errorf("integrate step started CI (index %d) before its dependencies were done (%d)", n, s3Ready)
	}

	// S2 ran once and succeeded, so its script found both files.
	coders := s.RunsOf("coder")
	if len(coders) != 2 || coders[1].Outcome != "ok" {
		t.Fatalf("coder runs %+v, want two clean runs", coders)
	}

	// The integrate step's reviewer saw the whole requirement diff since the
	// base: S1's file as S2 renamed it, S2's doc and S1's test, not the base
	// commit the default branch gained meanwhile.
	reviewers := s.RunsOf("reviewer")
	if len(reviewers) != 3 {
		t.Fatalf("reviewer runs %+v, want S1, S2 and integrate", reviewers)
	}
	diff := s.ContextOf(reviewers[2].ID)["Diff since last review"]
	if got, want := DiffFiles(diff), []string{"add.go", "doc.go", "sum_test.go"}; !slices.Equal(got, want) {
		t.Errorf("integrate review diff files %v, want %v", got, want)
	}

	// Final remote state: two squashed step commits on the moved default branch.
	if n, _ := s.F.Git.Line(context.Background(), s.F.Remote, "rev-list", "--count", "refs/heads/main..refs/heads/foreman/"+ReqID); n != "2" {
		t.Errorf("requirement branch has %s commits beyond main, want 2", n)
	}
	files, _ := s.F.Git.Run(context.Background(), s.F.Remote, "ls-tree", "-r", "--name-only", "refs/heads/foreman/"+ReqID)
	if got := strings.Fields(files); !slices.Equal(got, []string{"add.go", "base.txt", "doc.go", "go.mod", "sum_test.go"}) {
		t.Errorf("requirement branch files %v", got)
	}
	if len(s.Gh.Created) != 1 || len(s.Gh.Merges) != 1 || s.Gh.Merges[0]["sha"] != s.RemoteHead() {
		t.Errorf("created %d PRs, merges %+v", len(s.Gh.Created), s.Gh.Merges)
	}
}
