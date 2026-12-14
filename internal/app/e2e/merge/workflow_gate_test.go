package merge

import (
	"context"
	"strings"
	"testing"

	. "github.com/andrewrong/foreman/internal/app/e2e/kit"
)

const workflowFile = ".github/workflows/x.yml"

// workflowScenario runs a requirement whose coder commit changes a workflow file,
// with the repository's own guardrail list (G-05) as the daemon loads it.
func workflowScenario(t *testing.T) *Scenario {
	t.Helper()
	s := NewScenario(t)
	s.Q.Push("coder", CoderCommits("change ci", map[string]string{workflowFile: "name: x\non: push\n", "sum.go": SumGo, "sum_test.go": SumTst}))
	s.UntilBp(120, "hold_guardrail", "done", "dropped")
	return s
}

func answerGuardrail(t *testing.T, s *Scenario, option string) {
	t.Helper()
	var ask string
	Query(t, s.App, `SELECT id FROM asks WHERE req_id = '`+ReqID+`' AND status = 'open'`, &ask)
	if err := s.App.Sched.Drafts().Blueprint().OwnerAnswer(context.Background(), ReqID, ask, option); err != nil {
		t.Fatal(err)
	}
}

// test:workflow-change-held-for-owner (D-436): a diff that touches .github/workflows
// is not merged by itself; the owner is asked, in Chinese, with the file named.
func TestWorkflowChangeHeldForOwner(t *testing.T) {
	t.Parallel()
	s := workflowScenario(t)
	if s.Bp() != "hold_guardrail" || len(s.Gh.Merges) != 0 {
		t.Fatalf("state %s merges %+v, want hold_guardrail and no merge", s.Bp(), s.Gh.Merges)
	}
	what := openAskText(s)
	if !strings.Contains(what, workflowFile) || !strings.Contains(what, "需要你批准") {
		t.Errorf("ask does not name the workflow file in Chinese:\n%s", what)
	}
}

// test:workflow-change-approved-merges (D-436): the owner's approval lets the merge go ahead.
func TestWorkflowChangeApprovedMerges(t *testing.T) {
	t.Parallel()
	s := workflowScenario(t)
	answerGuardrail(t, s, "grant")
	s.UntilBp(120, "done")
	if len(s.Gh.Merges) != 1 {
		t.Errorf("merges %+v after the approval, want 1", s.Gh.Merges)
	}
}

// test:workflow-change-rejected-no-merge (D-436): the owner's rejection (drop) ends the
// requirement without a merge.
func TestWorkflowChangeRejectedNoMerge(t *testing.T) {
	t.Parallel()
	s := workflowScenario(t)
	answerGuardrail(t, s, "drop")
	s.UntilBp(120, "dropped")
	if s.Bp() != "dropped" || len(s.Gh.Merges) != 0 {
		t.Errorf("state %s merges %+v, want dropped and no merge", s.Bp(), s.Gh.Merges)
	}
}

// test:workflow-free-diff-merges-unasked (D-436): a diff that touches no workflow merges with no ask.
func TestWorkflowFreeDiffMergesUnasked(t *testing.T) {
	t.Parallel()
	s := NewScenario(t)
	s.Q.Push("coder", CoderCommits("plain change", map[string]string{"sum.go": SumGo, "sum_test.go": SumTst}))
	s.UntilBp(120, "hold_guardrail", "done")
	var asks string
	Query(t, s.App, `SELECT COUNT(*) FROM asks WHERE req_id = '`+ReqID+`'`, &asks)
	if s.Bp() != "done" || len(s.Gh.Merges) != 1 || asks != "0" {
		t.Fatalf("state %s merges %+v asks %s, want done, one merge, no ask", s.Bp(), s.Gh.Merges, asks)
	}
}
