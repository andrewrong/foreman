package merge

import (
	"strings"
	"testing"

	. "github.com/andrewrong/foreman/internal/app/e2e/kit"
)

const failingTestLog = "=== RUN   TestSumIntegration\n--- FAIL: TestSumIntegration (0.00s)\nFAIL\n"

// test:github-ci-action-required-reaches-owner (D-196): a workflow run that ends action_required
// (a person must approve it in GitHub) is not a failure and not a pass: no fix step, no merge, and
// the step stops in a hold with one Chinese ask.
func TestGithubCiActionRequiredReachesOwner(t *testing.T) {
	t.Parallel()
	s := NewScenario(t)
	s.Gh.Set(func() { s.Gh.Plan = func(string, int) CiOutcome { return CiOutcome{Conclusion: "action_required"} } })
	untilTolerant(s, 200, "hold", func() bool { st, _, r := s.StepPos(Step2); return st == "waiting" && r == "hold" })
	if !hasHan(ownerAsk(t, s)) {
		t.Errorf("the ask has no Chinese")
	}
	if s.Count("S31") != 0 || s.Count("S32") != 0 || len(s.Gh.Merges) != 0 {
		t.Errorf("rows %v merges %+v: action_required is neither a failure nor a pass", s.Rows, s.Gh.Merges)
	}
}

// test:github-ci-conclusions-decide-l1 (D-196): through the real daemon, neutral and skipped pass L1
// and the requirement merges; timed_out is a failure (l1_fail, no rerun when the log names a failing
// test); startup_failure is rerun once and then fails.
func TestGithubCiConclusionsDecideL1(t *testing.T) {
	for _, c := range []string{"neutral", "skipped"} {
		t.Run(c+" passes", func(t *testing.T) {
			t.Parallel()
			s := NewScenario(t)
			s.Gh.Set(func() { s.Gh.Plan = func(string, int) CiOutcome { return CiOutcome{Conclusion: c} } })
			s.Finish()
			if s.Count("S31") != 0 || len(s.Gh.Merges) != 1 || s.Hold() != "none" {
				t.Errorf("rows %v merges %+v hold %s", s.Rows, s.Gh.Merges, s.Hold())
			}
		})
	}
	t.Run("timed_out fails", func(t *testing.T) {
		t.Parallel()
		s := NewScenario(t)
		s.Gh.Set(func() {
			s.Gh.Plan = func(string, int) CiOutcome { return CiOutcome{Conclusion: "timed_out", Log: failingTestLog} }
		})
		s.AtStep(Step2, "waiting", "check", "fix", 80)
		if s.Count("S31") == 0 || s.Gh.Reruns() != 0 || len(s.Gh.Merges) != 0 {
			t.Errorf("rows %v reruns %d merges %+v", s.Rows, s.Gh.Reruns(), s.Gh.Merges)
		}
	})
	t.Run("startup_failure is rerun once then fails", func(t *testing.T) {
		t.Parallel()
		s := NewScenario(t)
		s.Gh.Set(func() { s.Gh.Plan = func(string, int) CiOutcome { return CiOutcome{Conclusion: "startup_failure"} } })
		s.AtStep(Step2, "waiting", "check", "fix", 80)
		if n := s.Gh.Reruns(); n != 1 || s.Count("S31") == 0 {
			t.Errorf("rows %v reruns %d, want one rerun then l1_fail", s.Rows, n)
		}
	})
}

// test:github-ci-not-yet-reported-keeps-waiting (D-196): a run that is stale, or ends with a conclusion
// this code does not know, is not yet a result: never a pass (nothing merges), never a failure (no
// fix step), and not a hold; the step keeps waiting for CI.
func TestGithubCiNotYetReportedKeepsWaiting(t *testing.T) {
	for _, c := range []string{"stale", "brand_new_conclusion"} {
		t.Run(c, func(t *testing.T) {
			t.Parallel()
			s := NewScenario(t)
			s.Gh.Set(func() { s.Gh.Plan = func(string, int) CiOutcome { return CiOutcome{Conclusion: c} } })
			n := 0
			untilTolerant(s, 100, "forty ticks", func() bool { n++; return n > 40 })
			if s.Count("S31") != 0 || len(s.Gh.Merges) != 0 || s.Hold() != "none" {
				t.Errorf("rows %v merges %+v hold %s: %s must keep waiting", s.Rows, s.Gh.Merges, s.Hold(), c)
			}
			if st, _, _ := s.StepPos(Step2); st == "done" {
				t.Errorf("the step finished on a %s run", c)
			}
		})
	}
}

// test:github-merged-by-person-other-head (D-196): a person merged the PR at a head that is not the one
// foreman has: foreman's newest work may be missing from the default branch, so the step stops in a
// hold with a Chinese ask and sends no merge call.
func TestGithubMergedByPersonOtherHead(t *testing.T) {
	t.Parallel()
	s := NewScenario(t)
	s.AtStep(Step2, "queued", "merge", "", 80)
	s.Gh.Set(func() {
		s.Gh.Pr.State, s.Gh.Pr.Merged, s.Gh.MergedHead = "closed", true, strings.Repeat("ab", 20)
	})
	untilTolerant(s, 200, "hold", func() bool { st, _, r := s.StepPos(Step2); return st == "waiting" && r == "hold" })
	if !hasHan(ownerAsk(t, s)) {
		t.Errorf("the ask has no Chinese")
	}
	if n := s.Gh.Count(mergePath); n != 0 || s.Count("S44") != 0 {
		t.Errorf("merge sent %d times, rows %v: a merge of another head is not our merge", n, s.Rows)
	}
}
