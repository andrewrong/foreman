package retry

import (
	"context"
	"strings"
	"testing"

	. "github.com/andrewrong/foreman/internal/app/e2e/kit"

	"github.com/andrewrong/foreman/internal/app/failure"
	"github.com/andrewrong/foreman/internal/harness/scripted"
)

// coderDefect is a coder session that cannot go on because of a foreman defect.
func coderDefect() scripted.Script {
	return scripted.Script{Actions: []scripted.Action{
		{Write: &scripted.Write{Path: "$RUN_DIR/result.json", Content: `{"schema_version":1,"run_id":"{{RUN_ID}}","role":"coder","status":"spec_conflict",` +
			`"foreman_defect":{"reason":"CI reads a PR body line that foreman does not write","evidence":"log: missing line","workaround":"write the line into a commit message"}}`}},
		{Finish: &scripted.Finish{Turns: 2, Input: 200, Output: 20, Text: "blocked by foreman"}}}}
}

// D-138 2 end to end: a coder declares a foreman defect, the requirement is held
// (no retry spent, no further session however long the daemon runs), the owner
// is asked once, and a new foremand version resumes it so that it can finish.
func TestForemanDefectEndToEnd(t *testing.T) {
	t.Parallel()
	s := NewScenario(t)
	s.Q.Push("coder", coderDefect())
	s.Until(20, "the requirement is held", func() bool { return s.Hold() == "foreman" })
	if _, _, reason := s.StepPos(Step1); reason != "hold" {
		t.Errorf("step reason %q, want hold", reason)
	}
	for i := 0; i < 5; i++ { // time passes: nothing is dispatched
		s.Tick()
	}
	if n := len(s.RunsOf("coder")); n != 1 {
		t.Errorf("%d coder runs while held, want the one that reported the defect", n)
	}
	if n := len(s.RunsOf("rescuer")); n != 0 {
		t.Errorf("%d rescuer runs, a foreman defect is not a rescue", n)
	}
	if n := s.Counter(Step1, "check_fail") + s.Counter(Step1, "bad_result") + s.Counter(Step1, "infra"); n != 0 {
		t.Errorf("retry counters sum to %d, want 0", n)
	}
	var open int
	var category string
	Query(t, s.App, `SELECT COUNT(*), COALESCE(MAX(category), '') FROM asks WHERE status = 'open'`, &open, &category)
	if open != 1 || category != "F" {
		t.Errorf("%d open asks of category %q, want one of F", open, category)
	}

	if lines := strings.Join(s.App.IssueLines(), "\n"); !strings.Contains(lines, "R-m1-1") && !strings.Contains(lines, Step1[:strings.Index(Step1, "/")]) {
		t.Errorf("foreman status does not list the held requirement:\n%s", lines)
	}

	// foremand starts again as the same version: still held. A new version resumes.
	ctx := context.Background()
	if r, err := failure.ResumeForemanHolds(ctx, s.App.Stores.Work, s.App.Engine, "version-1"); err != nil || len(r) != 1 {
		t.Fatalf("first version resumed %v, %v", r, err)
	}
	s.Q.Push("coder", CoderCommits("after the foreman fix", OkFiles()))
	s.Finish()
	if h := s.Hold(); h != "none" {
		t.Errorf("hold %q after the resume, want none", h)
	}
	if n := len(s.RunsOf("coder")); n != 2 {
		t.Errorf("%d coder runs, want the defect and the one after the resume", n)
	}
}

// coderOkUnchanged ends ok without a new commit, reporting the HEAD that is
// already on the branch.
func coderOkUnchanged() scripted.Script {
	return scripted.Script{Actions: []scripted.Action{
		{Write: &scripted.Write{Path: "$RUN_DIR/result.json", Content: `{"schema_version":1,"run_id":"{{RUN_ID}}","role":"coder","status":"ok","commits":["{{HEAD}}"],` +
			`"acceptance":[{"id":"A1","result":"pass","evidence":"nothing to change"}]}`}},
		{Finish: &scripted.Finish{Turns: 1, Input: 50, Output: 5, Text: "work already complete"}}}}
}

// A requirement held for a foreman defect that a coder blamed on a check
// finding: after a new foremand version resumes it, the next coder is told the
// finding may be fixed by that version, and finishing ok on the unchanged HEAD
// sends the step to check again instead of repeating the defect report.
func TestForemanResumeRechecksCommittedWork(t *testing.T) {
	t.Parallel()
	s := NewScenario(t)
	s.Q.Push("coder", CoderCommits("first try", map[string]string{"sum.go": SumGo, "sum_test.go": brokenTst}))
	s.Q.Push("coder", coderDefect())
	s.Until(40, "held after a check finding", func() bool { return s.Hold() == "foreman" })
	if n := len(s.RunsOf("check")); n != 1 {
		t.Fatalf("%d check runs before the resume, want 1", n)
	}
	if r, err := failure.ResumeForemanHolds(context.Background(), s.App.Stores.Work, s.App.Engine, "version-2"); err != nil || len(r) != 1 {
		t.Fatalf("resumed %v, %v", r, err)
	}
	s.Q.Push("coder", coderOkUnchanged())
	s.Until(40, "the check runs again", func() bool { return len(s.RunsOf("check")) >= 2 })
	coders := s.RunsOf("coder")
	if len(coders) != 3 {
		t.Fatalf("%d coder runs, want 3", len(coders))
	}
	ctx := s.ContextOf(coders[2].ID)
	g := ctx["Guidance from the rescuer"]
	for _, want := range []string{"new foreman version", "do not report", "status ok"} {
		if !strings.Contains(g, want) {
			t.Errorf("resumed coder guidance lacks %q: %q", want, g)
		}
	}
	if !strings.Contains(ctx["Previous failure"], "TestSumBroken") {
		t.Errorf("the check finding is no longer in the context: %v", ctx)
	}
}
