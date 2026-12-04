package merge

import (
	"context"
	"database/sql"
	"strings"
	"testing"

	. "github.com/andrewrong/foreman/internal/app/e2e/kit"
)

const ciFailLog = "=== RUN   TestSumIntegration\n--- FAIL: TestSumIntegration (0.00s)\nFAIL\n"

// spendRepairRounds sets the requirement's general repair budget to spent, as
// a check failure and a review request leave it (R-optdesk-107).
func spendRepairRounds(s *Scenario) {
	s.T.Helper()
	err := s.App.Stores.Work.Write(context.Background(), func(tx *sql.Tx) error {
		_, err := tx.Exec(`UPDATE requirements SET bp = json_set(bp, '$.repair_rounds', 2) WHERE id = ?`, ReqID)
		return err
	})
	if err != nil {
		s.T.Fatal(err)
	}
}

// test:e2e-ci-fail-extra-round-reaches-coder (D-304): the first CI failure
// arrives with the general repair budget spent. The requirement used to be handed
// off at once and the coder never saw the failure (R-optdesk-107); now a coder
// session runs whose Previous failure is the CI log, and its fix merges.
func TestE2eCiFailExtraRoundReachesCoder(t *testing.T) {
	t.Parallel()
	s := NewScenario(t)
	failHead := ""
	s.Gh.Set(func() {
		s.Gh.Plan = func(head string, _ int) CiOutcome {
			if failHead == "" {
				failHead = head
			}
			if head == failHead {
				return CiOutcome{Conclusion: "failure", Log: ciFailLog}
			}
			return CiOutcome{Conclusion: "success"}
		}
	})
	s.Q.Push("coder", CoderCommits("implement Sum", OkFiles()))
	repair := CoderCommits("repair CI", map[string]string{"notes.txt": "ci repaired\n"})
	repair.NeedFresh = true // every repair round starts a new session (D-301)
	s.Q.Push("coder", repair)
	s.UntilBp(60, "checking") // the machine row exists once the coder has been dispatched
	spendRepairRounds(s)
	s.UntilBp(200, "done", "handed_off")
	if s.Bp() != "done" {
		t.Fatalf("state %s, want done: the CI failure must go to the coder, not to the owner", s.Bp())
	}
	coders := s.RunsOf("coder")
	if len(coders) != 2 {
		t.Fatalf("%d coder runs, want 2 (the second one repairs CI): %+v", len(coders), coders)
	}
	// the repair coder's Previous failure is built from the check findings (D-242): the CI log must be one
	var n int
	var problem, tail string
	Query(t, s.App, `SELECT count(*), COALESCE(max(problem), ''), COALESCE(max(log_tail), '') FROM findings WHERE req_id = '`+ReqID+`' AND kind = 'check'`, &n, &problem, &tail)
	if n != 1 || !strings.Contains(problem+tail, "TestSumIntegration") {
		t.Errorf("%d check findings, problem %q tail %q: want the one CI failure", n, problem, tail)
	}
}

// test:e2e-ci-fail-repeat-signature-hands-off (D-304): the extra round did not
// fix it and CI fails with the same signature again: the requirement is handed
// off after exactly one extra coder session.
func TestE2eCiFailRepeatSignatureHandsOff(t *testing.T) {
	t.Parallel()
	s := NewScenario(t)
	s.Gh.Set(func() {
		s.Gh.Plan = func(string, int) CiOutcome { return CiOutcome{Conclusion: "failure", Log: ciFailLog} }
	})
	s.Q.Push("coder", CoderCommits("implement Sum", OkFiles()))
	repair := CoderCommits("try to repair CI", map[string]string{"notes.txt": "attempt\n"})
	repair.NeedFresh = true
	s.Q.Push("coder", repair)
	s.UntilBp(60, "checking") // the machine row exists once the coder has been dispatched
	spendRepairRounds(s)
	s.UntilBp(200, "done", "handed_off")
	if s.Bp() != "handed_off" {
		t.Fatalf("state %s, want handed_off", s.Bp())
	}
	if coders := s.RunsOf("coder"); len(coders) != 2 {
		t.Fatalf("%d coder runs, want 2 (one extra round, then the hand-off): %+v", len(coders), coders)
	}
}
