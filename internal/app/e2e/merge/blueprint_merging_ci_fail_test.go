package merge

import (
	"strings"
	"testing"

	. "github.com/andrewrong/foreman/internal/app/e2e/kit"
)

// test:e2e-merging-ci-fail-reaches-coder (D-446): CI passes in ci_wait, then the
// merge stage's own L1 re-read finds a real failure (R-pairfob-24: "unexpected
// event l1_fail in merging", handed off with the coder never told). Now the
// requirement goes back to the coder, whose Previous failure is that CI log, and
// the repair merges.
func TestE2eMergingCiFailReachesCoder(t *testing.T) {
	t.Parallel()
	s := NewScenario(t)
	failHead := ""
	s.Gh.Set(func() {
		s.Gh.Plan = func(head string, _ int) CiOutcome {
			if failHead == "" {
				failHead = head
			}
			if head == failHead && s.Bp() == "merging" {
				return CiOutcome{Conclusion: "failure", Log: ciFailLog}
			}
			return CiOutcome{Conclusion: "success"}
		}
	})
	s.Q.Push("coder", CoderCommits("implement Sum", OkFiles()))
	repair := CoderCommits("repair CI", map[string]string{"notes.txt": "ci repaired\n"})
	repair.NeedFresh = true // every repair round starts a new session (D-301)
	s.Q.Push("coder", repair)
	s.UntilBp(200, "done", "handed_off")
	if s.Bp() != "done" {
		t.Fatalf("state %s, want done: the merge-stage CI failure must go to the coder", s.Bp())
	}
	if coders := s.RunsOf("coder"); len(coders) != 2 {
		t.Fatalf("%d coder runs, want 2 (the second one repairs CI): %+v", len(coders), coders)
	}
	var n int
	var problem, tail string
	Query(t, s.App, `SELECT count(*), COALESCE(max(problem), ''), COALESCE(max(log_tail), '') FROM findings WHERE req_id = '`+ReqID+`' AND kind = 'check'`, &n, &problem, &tail)
	if n != 1 || !strings.Contains(problem+tail, "TestSumIntegration") {
		t.Errorf("%d check findings, problem %q tail %q: want the one CI failure", n, problem, tail)
	}
}
