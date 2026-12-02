package retry

import (
	"fmt"
	"strings"
	"testing"
	"time"

	. "github.com/andrewrong/foreman/internal/app/e2e/kit"
)

// brokenTest is a test that fails; each n names a different test, because the
// same failure a second time goes straight to rescue (D-138 1).
func brokenTest(n int) string {
	return strings.Replace(brokenTst, "TestSumBroken", fmt.Sprintf("TestSumBroken%c", 'a'+n), 1)
}

const (
	brokenTst = "package sum\n\nimport \"testing\"\n\nfunc TestSumBroken(t *testing.T) {\n\tt.Fatal(\"Sum is not finished\")\n}\n"
	extraGo   = "package sum\n\n// Add3 adds three ints.\nfunc Add3(a, b, c int) int { return Sum(Sum(a, b), c) }\n"
)

// A failing L0 sends the step back to code (S50) and the next coder Run is
// given the check finding: failing test names and the log tail, under the
// "Previous failure" section of PF-CTX. The second commit passes and the
// requirement reaches done; the fixed finding is closed and the counter reset.
func TestCheckFailReachesNextContext(t *testing.T) {
	t.Parallel()
	s := NewScenario(t)
	s.Q.Push("coder", CoderCommits("first try", map[string]string{"sum.go": SumGo, "sum_test.go": brokenTst}))
	s.Q.Push("coder", CoderCommits("fix the test", OkFiles()))
	s.Finish()
	s.WantRows("S04", "S40", "S05", "S50", "S04", "S40", "S05", "S41", "S06", "S42", "S10", "S07", "S29", "S08", "S44")

	coders := s.RunsOf("coder")
	if len(coders) != 2 {
		t.Fatalf("coder runs %+v, want 2", coders)
	}
	checks := s.RunsOf("check")
	if len(checks) != 2 || checks[0].Outcome != "check_failed" || checks[1].Outcome != "ok" {
		t.Errorf("check runs %+v, want check_failed then ok", checks)
	}
	first, second := s.ContextOf(coders[0].ID), s.ContextOf(coders[1].ID)
	if _, ok := first["Previous failure"]; ok {
		t.Error("first coder context has a Previous failure section")
	}
	prev, ok := second["Previous failure"]
	if !ok {
		t.Fatalf("second coder context lacks the Previous failure section: %v", second)
	}
	if !strings.Contains(prev, "Failing tests: TestSumBroken") {
		t.Errorf("failing test name missing from %q", prev)
	}
	if !strings.Contains(prev, "--- FAIL: TestSumBroken") {
		t.Errorf("log tail missing from %q", prev)
	}
	// PF-CTX order: the failure comes after the stable requirement content.
	if strings.Index(s.RawContext(coders[1].ID), "## Previous failure") < strings.Index(s.RawContext(coders[1].ID), "## Requirement") {
		t.Error("Previous failure rendered before the requirement")
	}

	var status string
	Query(t, s.App, `SELECT status FROM findings WHERE scope = 'R-m1/S1' AND kind = 'check'`, &status)
	if status != "closed" {
		t.Errorf("check finding status %s after check_pass, want closed", status)
	}
	if n := s.Counter(Step1, "check_fail"); n != 0 {
		t.Errorf("check_fail counter %d after check_pass, want 0", n)
	}
	// One failure is below cap-1: no model upgrade yet.
	if got := Models(coders); strings.Join(got, ",") != "sonnet,sonnet" {
		t.Errorf("coder models %v", got)
	}
}

// review_changes: the reviewer's findings go back to the coder (S52,
// review_rounds++), whose rerun context lists them as open findings. The
// reviewer's second context carries only the delta since last_reviewed_sha
// and is free of coder-only material.
func TestReviewerContextDeltaOnly(t *testing.T) {
	t.Parallel()
	s := NewScenario(t)
	s.Q.Push("coder", CoderCommits("implement Sum", OkFiles()))
	s.Q.Push("coder", CoderCommits("address review", map[string]string{"extra.go": extraGo}))
	s.Q.Push("reviewer", ReviewerSays("changes", "sum.go", 3, "Sum needs a three-argument companion"))
	s.Q.Push("reviewer", ReviewerSays("approve", "sum.go", 3))

	s.Until(40, "back in code after review_changes", func() bool {
		st, stage, _ := s.StepPos(Step1)
		return st == "queued" && stage == "code" && s.Counter(Step1, "review_rounds") == 1
	})
	reviewed := s.SessionHead()
	var last string
	Query(t, s.App, `SELECT COALESCE(last_reviewed_sha, '') FROM steps WHERE id = 'R-m1/S1'`, &last)
	if last != reviewed {
		t.Fatalf("last_reviewed_sha %q, want the head the reviewer saw %q", last, reviewed)
	}
	s.Finish()
	s.WantRows("S04", "S40", "S05", "S41", "S06", "S52", "S04", "S40", "S05", "S41", "S06", "S42", "S10", "S07", "S29", "S08", "S44")

	coders, reviewers := s.RunsOf("coder"), s.RunsOf("reviewer")
	if len(coders) != 2 || len(reviewers) != 2 {
		t.Fatalf("coder runs %d reviewer runs %d, want 2/2", len(coders), len(reviewers))
	}
	if reviewers[0].Outcome != "review_changes" || reviewers[1].Outcome != "ok" {
		t.Errorf("reviewer outcomes %+v", reviewers)
	}

	rerun := s.ContextOf(coders[1].ID)
	open, ok := rerun["Open findings"]
	if !ok || !strings.Contains(open, "[blocking]") || !strings.Contains(open, "sum.go:3") ||
		!strings.Contains(open, "three-argument companion") {
		t.Errorf("coder rerun context lacks the open finding: %q", open)
	}
	if _, ok := s.ContextOf(coders[0].ID)["Open findings"]; ok {
		t.Error("first coder context has open findings")
	}

	r1, r2 := s.ContextOf(reviewers[0].ID), s.ContextOf(reviewers[1].ID)
	if got := DiffFiles(r1["Diff since last review"]); strings.Join(got, ",") != "sum.go,sum_test.go" {
		t.Errorf("round 1 diff files %v, want the whole step", got)
	}
	if got := DiffFiles(r2["Diff since last review"]); strings.Join(got, ",") != "extra.go" {
		t.Errorf("round 2 diff files %v, want only the delta since last_reviewed_sha", got)
	}
	if !strings.Contains(r2["Open findings"], "three-argument companion") {
		t.Errorf("round 2 reviewer context lacks the open finding: %q", r2["Open findings"])
	}
	for _, banned := range []string{"Previous failure", "Other steps", "Discoveries and answered unknowns", "Relevant files"} {
		if _, ok := r2[banned]; ok {
			t.Errorf("reviewer context has coder-only section %q", banned)
		}
	}

	var status string
	Query(t, s.App, `SELECT status FROM findings WHERE scope = 'R-m1/S1' AND kind = 'review'`, &status)
	if status != "closed" {
		t.Errorf("review finding status %s after approval, want closed", status)
	}
	// Review round 1 reached cap-1 of 2: the rerun coder keeps its model (D-220).
	if got := Models(coders); strings.Join(got, ",") != "sonnet,sonnet" {
		t.Errorf("coder models %v, want sonnet twice", got)
	}
}

// retry_upgrade at the integration level: the Run row and the harness
// invocation built for it carry sonnet even once check_fail reached cap-1 (2 of 3) (D-220),
// and a passing check resets the counter.
func TestM1RetryModelEscalation(t *testing.T) {
	t.Parallel()
	s := NewScenario(t)
	bad := CoderCommits("broken", map[string]string{"sum.go": SumGo, "sum_test.go": brokenTst})
	s.Q.Push("coder", bad)
	s.Q.Push("coder", CoderCommits("still broken", map[string]string{"extra.go": extraGo, "sum_test.go": brokenTest(1)}))
	s.Q.Push("coder", CoderCommits("fixed", OkFiles()))
	s.Finish()
	s.WantRows("S50", "S50", "S41", "S42")

	coders := s.RunsOf("coder")
	want := []string{"sonnet", "sonnet", "sonnet"}
	if got := Models(coders); strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("coder run models %v, want %v", got, want)
	}
	for _, r := range coders {
		if got := s.InvocationModel(r.ID); got != r.Model {
			t.Errorf("run %s: invocation model %q, run row %q", r.ID, got, r.Model)
		}
	}
	// Reviewers keep the configured model; there is no upgrade for them.
	for _, r := range s.RunsOf("reviewer") {
		if r.Model != "opus" || s.InvocationModel(r.ID) != "opus" {
			t.Errorf("reviewer run %+v", r)
		}
	}
}

// At the cap the failure escalates: the step waits for a rescuer, which is
// dispatched (D-112) and here asks the owner; no further coder Run is created
// and the requirement does not move on, however long the clock runs.
func TestM1CheckFailCapEscalatesToRescue(t *testing.T) {
	t.Parallel()
	s := NewScenario(t)
	s.Q.Push("rescuer", rescuerWrites(askOwnerFields))
	for i := 1; i <= 4; i++ { // a repeated identical commit would be "nothing to commit"
		s.Q.Push("coder", CoderCommits(fmt.Sprintf("attempt %d", i), map[string]string{"sum.go": SumGo, "sum_test.go": brokenTest(i),
			"attempt.txt": fmt.Sprintf("%d\n", i)}))
	}
	s.Until(60, "escalation", func() bool { _, _, reason := s.StepPos(Step1); return reason == "rescue" })
	s.WantRows("S50", "S50", "S50", "S51+esc")
	if rs := s.RunsOf("rescuer"); len(rs) != 1 || rs[0].Status != "pending" || rs[0].Model != "opus" {
		t.Errorf("rescuer runs %+v at escalation, want one pending opus Run", rs)
	}
	if n := s.Count("S50"); n != 3 {
		t.Errorf("S50 hit %d times, want 3 (check_fail cap)", n)
	}
	coders := s.RunsOf("coder")
	if got := Models(coders); strings.Join(got, ",") != "sonnet,sonnet,opus,opus" {
		t.Errorf("coder models %v: want the upgrade from the third Run on", got)
	}

	// The rescuer has the 30m of D-153 to answer; let it do so before the clock jumps.
	s.Until(60, "rescuer asked the owner", func() bool { _, _, reason := s.StepPos(Step1); return reason == "hold" })
	for i := 0; i < 12; i++ { // a day of ticks
		s.Clk.Advance(2 * time.Hour)
		s.Tick()
	}
	if got := len(s.RunsOf("coder")); got != 4 {
		t.Errorf("%d coder runs after escalation, want 4", got)
	}
	st, stage, reason := s.StepPos(Step1)
	if st != "waiting" || stage != "check" || reason != "hold" {
		t.Errorf("step %s/%s/%s, want waiting/check/hold after the rescuer asked the owner", st, stage, reason)
	}
	rescuers := s.RunsOf("rescuer")
	if len(rescuers) != 1 || rescuers[0].Status != "ended" || rescuers[0].Model != "opus" {
		t.Errorf("rescuer runs %+v, want one ended opus Run", rescuers)
	}
	if n := s.Counter(Step1, "rescues"); n != 1 {
		t.Errorf("rescues %d, want 1", n)
	}
	var hold string
	Query(t, s.App, `SELECT hold FROM requirements WHERE id = 'R-m1'`, &hold)
	t.Logf("requirement hold after step escalation: %s", hold)
	if st2, _, why := s.StepPos(Step2); st2 != "waiting" || why != "deps" {
		t.Errorf("integrate step %s/%s, want waiting/deps", st2, why)
	}
	if len(s.RunsOf("reviewer")) != 0 || len(s.Gh.Created) != 0 {
		t.Error("work went on past the escalated step")
	}
}

// A session that exits cleanly with an invalid result.json is a bad_result:
// the same stage reruns (S75) and a valid result resets the counter.
func TestM1BadResultRerunsAndResets(t *testing.T) {
	t.Parallel()
	s := NewScenario(t)
	s.Q.Push("coder", CoderBadResult())
	s.Q.Push("coder", CoderBadResult())
	s.Q.Push("coder", CoderCommits("implement Sum", OkFiles()))
	s.Finish()
	s.WantRows("S04", "S75", "S04", "S75", "S04", "S40", "S05", "S41", "S06", "S42")

	coders := s.RunsOf("coder")
	if len(coders) != 3 || coders[0].Outcome != "bad_result" || coders[1].Outcome != "bad_result" || coders[2].Outcome != "ok" {
		t.Fatalf("coder runs %+v", coders)
	}
	if n := s.Counter(Step1, "bad_result"); n != 0 {
		t.Errorf("bad_result counter %d after a valid result, want 0 (any_valid_result)", n)
	}
	if got := Models(coders); strings.Join(got, ",") != "sonnet,sonnet,sonnet" {
		t.Errorf("bad results must not upgrade the model: %v", got)
	}
}

// bad_result at its cap (2) escalates like any other cap: the step waits for
// the rescuer and no further coder Run starts.
func TestM1BadResultCapEscalates(t *testing.T) {
	t.Parallel()
	s := NewScenario(t)
	s.Q.Push("rescuer", rescuerWrites(askOwnerFields))
	s.Q.Push("coder", CoderBadResult())
	s.Until(40, "escalation", func() bool { _, _, reason := s.StepPos(Step1); return reason == "rescue" })
	s.WantRows("S75", "S75", "S76+esc")
	for i := 0; i < 10; i++ {
		s.Tick()
	}
	if got := len(s.RunsOf("coder")); got != 3 {
		t.Errorf("%d coder runs, want 3 (two reruns, then escalation)", got)
	}
	if st, _, reason := s.StepPos(Step1); st != "waiting" || reason != "hold" {
		t.Errorf("step %s/%s, want waiting/hold", st, reason)
	}
	if rs := s.RunsOf("rescuer"); len(rs) != 1 || rs[0].Status != "ended" {
		t.Errorf("rescuer runs %+v", rs)
	}
}
