package merge

import (
	"strings"
	"testing"

	. "github.com/andrewrong/foreman/internal/app/e2e/kit"
)

// test:github-pr-closed-while-waiting-for-ci (D-196): the PR is closed by a person while the
// integrate step waits for CI. foreman does not open a second PR over it; the step goes to a hold
// with a Chinese ask.
func TestGithubPrClosedWhileWaitingForCi(t *testing.T) {
	t.Parallel()
	s := NewScenario(t)
	s.Gh.Set(func() { s.Gh.Pending = true })
	s.AtStep(Step2, "waiting", "check", "ci", 80)
	s.Gh.Set(func() { s.Gh.Pr.State = "closed" })
	untilTolerant(s, 200, "hold", func() bool { st, _, r := s.StepPos(Step2); return st == "waiting" && r == "hold" })
	if !hasHan(ownerAsk(t, s)) {
		t.Errorf("the ask has no Chinese")
	}
	s.Gh.Set(func() {
		if len(s.Gh.Created) != 1 {
			t.Errorf("%d PRs created, want only the first", len(s.Gh.Created))
		}
	})
}

// test:github-pr-merged-by-person-while-waiting-for-ci (D-196): a person merges the PR while the
// integrate step waits for CI. When the merged head is the one foreman has (or contains it), the
// requirement finishes through the merge step's already-merged path with no merge call of ours and
// no second PR; when the merged head is another commit, the step stops in a hold with a Chinese ask.
func TestGithubPrMergedByPersonWhileWaitingForCi(t *testing.T) {
	t.Run("our head is done", func(t *testing.T) {
		t.Parallel()
		s := NewScenario(t)
		s.Gh.Set(func() { s.Gh.Pending = true })
		s.AtStep(Step2, "waiting", "check", "ci", 80)
		s.Gh.Set(func() { s.Gh.Pr.State, s.Gh.Pr.Merged = "closed", true })
		s.Finish()
		s.Gh.Set(func() {
			if len(s.Gh.Created) != 1 || len(s.Gh.Merges) != 0 {
				t.Errorf("created %d PRs, merge calls %+v: want the first PR only and no merge of ours", len(s.Gh.Created), s.Gh.Merges)
			}
		})
		if s.Count("S44") == 0 || s.Hold() != "none" {
			t.Errorf("rows %v hold %s: want done through S44", s.Rows, s.Hold())
		}
	})
	t.Run("another head asks the owner", func(t *testing.T) {
		t.Parallel()
		s := NewScenario(t)
		s.Gh.Set(func() { s.Gh.Pending = true })
		s.AtStep(Step2, "waiting", "check", "ci", 80)
		s.Gh.Set(func() { s.Gh.Pr.State, s.Gh.Pr.Merged, s.Gh.MergedHead = "closed", true, strings.Repeat("ab", 20) })
		untilTolerant(s, 200, "hold", func() bool { st, _, r := s.StepPos(Step2); return st == "waiting" && r == "hold" })
		if !hasHan(ownerAsk(t, s)) || s.Count("S44") != 0 {
			t.Errorf("rows %v: want a Chinese ask and no completion", s.Rows)
		}
	})
}
