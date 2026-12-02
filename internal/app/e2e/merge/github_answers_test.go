package merge

import (
	"testing"

	. "github.com/andrewrong/foreman/internal/app/e2e/kit"
)

const mergePath = "PUT /repos/acme/widgets/pulls/7/merge"

func hasHan(s string) bool {
	for _, r := range s {
		if r >= 0x4e00 && r <= 0x9fff {
			return true
		}
	}
	return false
}

// ownerAsk is the one open H7 ask: the Chinese text the owner reads.
func ownerAsk(t *testing.T, s *Scenario) string {
	t.Helper()
	var n int
	Query(t, s.App, `SELECT COUNT(*) FROM asks WHERE status = 'open' AND h_item = 'H7'`, &n)
	if n != 1 {
		t.Fatalf("%d open H7 asks, want exactly one", n)
	}
	var what string
	Query(t, s.App, `SELECT what FROM asks WHERE status = 'open' AND h_item = 'H7'`, &what)
	return what
}

// test:github-merge-refusals-reach-owner (D-196): a merge GitHub refuses for a reason only a person
// can clear (branch protection, a closed PR, a PR or branch that is gone, a refused credential)
// stops the step in a hold after one call, with one Chinese ask (H7); it does not loop on backoff and
// does not start a fix step. The real daemon, Gate, state machine and notify queue run; only
// GitHub is the fake.
func TestGithubMergeRefusalsReachOwner(t *testing.T) {
	for _, c := range []struct {
		name   string
		status int
		msg    string
	}{
		{"branch protection review", 405, "At least 1 approving review is required by reviewers with write access."},
		{"repository rule", 405, "Repository rule violations found"},
		{"branch deleted", 404, "Not Found"},
		{"bad credentials", 401, "Bad credentials"},
		{"token without permission", 403, "Resource not accessible by personal access token"},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			s := NewScenario(t)
			s.Gh.Set(func() { s.Gh.MergeFail = func(string) (int, string) { return c.status, c.msg } })
			untilTolerant(s, 200, "hold", func() bool { st, _, r := s.StepPos(Step2); return st == "waiting" && r == "hold" })
			if !hasHan(ownerAsk(t, s)) {
				t.Errorf("the ask has no Chinese")
			}
			if n := s.Gh.Count(mergePath); n != 1 {
				t.Errorf("merge sent %d times, want 1", n)
			}
			if s.Count("S58") != 0 {
				t.Errorf("rows %v: a refusal must not start a fix step", s.Rows)
			}
		})
	}
}

// test:github-merge-moved-head-is-reread (D-196): a head or base moved under the merge (409 or 405)
// is looked at again on the next tick: no merge_conflict row, no fix step, no hold; the merge then
// goes through.
func TestGithubMergeMovedHeadIsReread(t *testing.T) {
	for _, c := range []struct {
		name   string
		status int
		msg    string
	}{
		{"head modified", 409, "Head branch was modified. Review and try the merge again."},
		{"base modified", 405, "Base branch was modified. Review and try the merge again."},
		{"checks still pending", 405, "Required status check \"ci\" is expected."},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			s := NewScenario(t)
			calls := 0
			s.Gh.Set(func() {
				s.Gh.MergeFail = func(string) (int, string) {
					if calls++; calls <= 2 {
						return c.status, c.msg
					}
					return 0, ""
				}
			})
			s.Finish()
			if s.Count("S58") != 0 || s.Hold() != "none" {
				t.Errorf("rows %v hold %s: a moved head is a re-read, not a conflict", s.Rows, s.Hold())
			}
			if n := s.Gh.Count(mergePath); n != 3 {
				t.Errorf("merge sent %d times, want 3 (two refused, one through)", n)
			}
			if len(s.Gh.Merges) != 3 || s.Pr("head_sha") == "" {
				t.Errorf("merges %+v", s.Gh.Merges)
			}
		})
	}
}

// test:github-merge-pr-state-changed-by-human (D-196): the PR was merged by a person before foreman's
// merge: done without a merge call. It was closed by a person: a hold with a Chinese ask.
func TestGithubMergePrStateChangedByHuman(t *testing.T) {
	t.Run("already merged", func(t *testing.T) {
		t.Parallel()
		s := NewScenario(t)
		s.AtStep(Step2, "queued", "merge", "", 80)
		s.Gh.Set(func() { s.Gh.Pr.State, s.Gh.Pr.Merged = "closed", true })
		s.Finish()
		if n := s.Gh.Count(mergePath); n != 0 {
			t.Errorf("merge sent %d times for a PR that is already merged", n)
		}
		if s.Hold() != "none" || s.Count("S44") != 1 {
			t.Errorf("rows %v hold %s", s.Rows, s.Hold())
		}
	})
	t.Run("closed by a person", func(t *testing.T) {
		t.Parallel()
		s := NewScenario(t)
		s.AtStep(Step2, "queued", "merge", "", 80)
		s.Gh.Set(func() { s.Gh.Pr.State = "closed" })
		untilTolerant(s, 200, "hold", func() bool { st, _, r := s.StepPos(Step2); return st == "waiting" && r == "hold" })
		if !hasHan(ownerAsk(t, s)) {
			t.Errorf("the ask has no Chinese")
		}
		if n := s.Gh.Count(mergePath); n != 0 {
			t.Errorf("merge sent %d times for a closed PR", n)
		}
	})
}

// test:github-secondary-rate-limit-backs-off (D-196): GitHub's secondary rate limit (403 with
// Retry-After, no remaining-0 header) is waited out, not taken for a bad credential: no hold, no
// notice, and the merge goes through once the limit lifts.
func TestGithubSecondaryRateLimitBacksOff(t *testing.T) {
	t.Parallel()
	s := NewScenario(t)
	s.AtStep(Step2, "queued", "merge", "", 80)
	s.Gh.Set(func() { s.Gh.SecondaryLimit = 3 })
	s.Finish()
	if s.Hold() != "none" || len(s.Gh.Merges) != 1 {
		t.Errorf("hold %s merges %+v rows %v", s.Hold(), s.Gh.Merges, s.Rows)
	}
	var n int
	Query(t, s.App, `SELECT COUNT(*) FROM notify_queue WHERE kind = 'hold_notice'`, &n)
	if n != 0 {
		t.Errorf("%d hold notices for a rate limit", n)
	}
}
