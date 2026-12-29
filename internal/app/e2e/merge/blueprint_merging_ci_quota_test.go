package merge

import (
	"testing"
	"time"

	. "github.com/andrewrong/foreman/internal/app/e2e/kit"
)

// test:e2e-merging-ci-quota-waits (D-684): CI passes in ci_wait, then the merge
// stage's re-read finds jobs GitHub refused to start: the requirement waits, no
// coder runs, and it merges once the jobs run.
func TestE2eMergingCiQuotaWaits(t *testing.T) {
	t.Parallel()
	s := NewScenario(t)
	quota, green := false, false
	s.Gh.Set(func() {
		s.Gh.Plan = func(string, int) CiOutcome {
			quota = quota || s.Bp() == "merging"
			if quota && !green {
				return CiOutcome{Conclusion: "failure", NoSteps: true, Annotation: "The job was not started because your spending limit needs to be increased."}
			}
			return CiOutcome{Conclusion: "success"}
		}
	})
	s.Q.Push("coder", CoderCommits("implement Sum", OkFiles()))
	s.UntilBp(200, "waiting", "done", "handed_off")
	if st, why := s.Bp(), BpField(t, s.App, "$.reason"); st != "waiting" || why != "ci_quota" {
		t.Fatalf("state %s reason %s, want waiting ci_quota", st, why)
	}
	s.Gh.Set(func() { green = true })
	s.Clk.Advance(16 * time.Minute)
	s.UntilBp(200, "done", "handed_off")
	if st, n := s.Bp(), len(s.RunsOf("coder")); st != "done" || n != 1 {
		t.Fatalf("state %s coder runs %d, want done and 1", st, n)
	}
}
