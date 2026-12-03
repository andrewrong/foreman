package merge

import (
	"testing"

	. "github.com/andrewrong/foreman/internal/app/e2e/kit"
)

const mergePath = "PUT /repos/acme/widgets/pulls/7/merge"

// Blueprint ports of the legacy GitHub merge scenarios (D-262): the same fake
// GitHub, the real daemon, the blueprint executor as the only flow.

// test:github-ci-conclusions-decide-l1: neutral and skipped pass CI and the requirement merges.
func TestGithubCiConclusionsDecideL1(t *testing.T) {
	for _, c := range []string{"neutral", "skipped"} {
		t.Run(c+" passes", func(t *testing.T) {
			t.Parallel()
			s := NewScenario(t)
			s.Gh.Set(func() { s.Gh.Plan = func(string, int) CiOutcome { return CiOutcome{Conclusion: c} } })
			s.Finish()
			if len(s.Gh.Merges) != 1 || s.Bp() != "done" {
				t.Errorf("merges %+v state %s", s.Gh.Merges, s.Bp())
			}
		})
	}
}

// test:github-ci-not-yet-reported-keeps-waiting: a stale run, or a conclusion this code does not
// know, is neither a pass (nothing merges) nor a failure (the coder is not restarted).
func TestGithubCiNotYetReportedKeepsWaiting(t *testing.T) {
	for _, c := range []string{"stale", "brand_new_conclusion"} {
		t.Run(c, func(t *testing.T) {
			t.Parallel()
			s := NewScenario(t)
			s.Gh.Set(func() { s.Gh.Plan = func(string, int) CiOutcome { return CiOutcome{Conclusion: c} } })
			s.UntilBp(80, "ci_wait")
			coders := len(s.RunsOf("coder"))
			n := 0
			s.UntilTolerant(200, "forty ticks in ci_wait", func() bool { n++; return n > 40 })
			if s.Bp() != "ci_wait" || len(s.Gh.Merges) != 0 || len(s.RunsOf("coder")) != coders {
				t.Errorf("state %s merges %+v coder runs %d (was %d): %s must keep waiting", s.Bp(), s.Gh.Merges, len(s.RunsOf("coder")), coders, c)
			}
		})
	}
}

// test:github-secondary-rate-limit-backs-off: the secondary rate limit is waited out and the
// merge goes through once it lifts; the owner gets no hold notice.
func TestGithubSecondaryRateLimitBacksOff(t *testing.T) {
	t.Parallel()
	s := NewScenario(t)
	s.Gh.Set(func() { s.Gh.SecondaryLimit = 3 })
	s.Finish()
	if s.Bp() != "done" || len(s.Gh.Merges) != 1 {
		t.Errorf("state %s merges %+v", s.Bp(), s.Gh.Merges)
	}
	var n int
	Query(t, s.App, `SELECT COUNT(*) FROM notify_queue WHERE kind = 'hold_notice'`, &n)
	if n != 0 {
		t.Errorf("%d hold notices for a rate limit", n)
	}
}

// test:github-merge-moved-head-is-reread: a head or base moved under the merge is looked at
// again on a later tick and the merge then goes through.
func TestGithubMergeMovedHeadIsReread(t *testing.T) {
	t.Parallel()
	s := NewScenario(t)
	calls := 0
	s.Gh.Set(func() {
		s.Gh.MergeFail = func(string) (int, string) {
			if calls++; calls <= 2 {
				return 409, "Head branch was modified. Review and try the merge again."
			}
			return 0, ""
		}
	})
	s.Finish()
	if s.Bp() != "done" || len(s.Gh.Merges) != 3 || s.Gh.Count(mergePath) != 3 {
		t.Errorf("state %s merges %+v merge calls %d, want two refused then one through", s.Bp(), s.Gh.Merges, s.Gh.Count(mergePath))
	}
}
