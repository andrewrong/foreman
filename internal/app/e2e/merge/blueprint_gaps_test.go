package merge

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	. "github.com/andrewrong/foreman/internal/app/e2e/kit"
)

// Blueprint e2e for the owner-facing GitHub outcomes the legacy flow told the
// owner about (D-196, D-193, guardrails): each ends with a hand-off or hold whose
// open ask carries the real reason, and nothing keeps the merge slot.

// settle ticks until the machine hands off or is done; every probe also moves the
// fake clock by 20 minutes so the infra backoff between retries runs out.
func settle(s *Scenario) {
	s.T.Helper()
	s.UntilTolerant(300, "handed_off or done", func() bool {
		s.Clk.Advance(20 * time.Minute)
		return slices.Contains([]string{"handed_off", "done"}, s.Bp())
	})
}

func openAskText(s *Scenario) string {
	s.T.Helper()
	var what string
	Query(s.T, s.App, `SELECT what FROM asks WHERE req_id = '`+ReqID+`' AND status = 'open' ORDER BY id DESC LIMIT 1`, &what)
	return what
}

// test:github-merge-refusals-reach-owner (D-196): GitHub refuses the merge for a reason only a
// person can fix (D-193); the same refusal is not retried for ever, the owner is asked
// with GitHub's words and the lease is released.
func TestGithubMergeRefusalsReachOwner(t *testing.T) {
	t.Parallel()
	s := NewScenario(t)
	s.Gh.Set(func() {
		s.Gh.MergeFail = func(string) (int, string) { return 422, "Required status check is expected" }
	})
	settle(s)
	if s.Bp() != "handed_off" {
		t.Fatalf("state %s, want handed_off", s.Bp())
	}
	if what := openAskText(s); !strings.Contains(what, "Required status check") {
		t.Errorf("ask lacks GitHub's reason:\n%s", what)
	}
	if open := s.Cfg.Ledger.Open(); len(open) != 0 {
		t.Errorf("lease still held after the hand-off: %+v", open)
	}
}

// test:blueprint-guardrail-hold-and-grant: a diff touching a guardrail path stops before
// the merge (hold_guardrail) with an ask; the owner's grant merges it (H21).
func TestBlueprintGuardrailHoldAndGrant(t *testing.T) {
	t.Parallel()
	s := NewScenario(t)
	s.Q.Push("coder", CoderCommits("touch constitution", map[string]string{"spec/constitution.yaml": "x: 1\n", "sum.go": SumGo, "sum_test.go": SumTst}))
	s.UntilBp(120, "hold_guardrail", "done")
	if s.Bp() != "hold_guardrail" || len(s.Gh.Merges) != 0 {
		t.Fatalf("state %s merges %+v, want hold_guardrail and no merge", s.Bp(), s.Gh.Merges)
	}
	if what := openAskText(s); !strings.Contains(what, "spec/constitution.yaml") {
		t.Errorf("ask does not name the guardrail file:\n%s", what)
	}
	var ask string
	Query(t, s.App, `SELECT id FROM asks WHERE req_id = '`+ReqID+`' AND status = 'open'`, &ask)
	if err := s.App.Sched.Drafts().Blueprint().OwnerAnswer(context.Background(), ReqID, ask, "grant"); err != nil {
		t.Fatal(err)
	}
	s.UntilBp(120, "done")
	if len(s.Gh.Merges) != 1 {
		t.Errorf("merges %+v after the grant, want 1", s.Gh.Merges)
	}
}
