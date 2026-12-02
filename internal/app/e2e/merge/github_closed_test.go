package merge

import (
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
