package merge

import (
	"context"
	"testing"

	. "github.com/andrewrong/foreman/internal/app/e2e/kit"
)

// test:guardrail-grant-matches-remote-head (D-624, follows D-318): the merge step
// held for a guardrail hit, then GitHub's update-branch adds a merge-main commit
// to the remote branch while the session repository's ref stays behind. The
// owner's grant must record the head the merge step compares (the PR head on
// the remote): the next merge run merges at once and asks nothing new.
func TestGuardrailGrantMatchesRemoteHead(t *testing.T) {
	t.Parallel()
	s := extraScenario(t, "cmd/**")
	s.Q.Push("coder", CoderCommits("touch cmd", map[string]string{"cmd/tool/main.go": "package main\n", "sum.go": SumGo, "sum_test.go": SumTst}))
	s.UntilBp(120, "hold_guardrail", "done")
	if s.Bp() != "hold_guardrail" {
		t.Fatalf("state %s, want hold_guardrail", s.Bp())
	}
	const branch = "foreman/" + ReqID
	before := s.F.RemoteSHA("refs/heads/" + branch)
	if err := s.F.GithubUpdateBranch(branch); err != nil {
		t.Fatal(err)
	}
	prHead := s.F.RemoteSHA("refs/heads/" + branch)
	if prHead == before {
		t.Fatal("update-branch did not move the remote head: the scenario has no lag")
	}
	var ask string
	Query(t, s.App, `SELECT id FROM asks WHERE req_id = '`+ReqID+`' AND status = 'open'`, &ask)
	if err := s.App.Sched.Drafts().Blueprint().OwnerAnswer(context.Background(), ReqID, ask, "grant"); err != nil {
		t.Fatal(err)
	}
	if got := BpField(t, s.App, "$.guardrail_approved_sha"); got != prHead {
		t.Errorf("grant recorded %s, want the remote PR head %s", got, prHead)
	}
	s.UntilBp(120, "done", "hold_guardrail")
	var asks int
	Query(t, s.App, `SELECT count(*) FROM asks WHERE req_id = '`+ReqID+`'`, &asks)
	if s.Bp() != "done" || len(s.Gh.Merges) != 1 || asks != 1 {
		t.Errorf("state %s merges %+v asks %d, want done, one merge and the one guardrail ask", s.Bp(), s.Gh.Merges, asks)
	}
}
