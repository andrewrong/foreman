package merge

import (
	"strings"
	"testing"

	. "github.com/andrewrong/foreman/internal/app/e2e/kit"
)

// test:github-pr-closed-while-waiting-for-ci (D-196, D-266): a person closes the PR while
// CI is being watched; the requirement hands off at once, the ask says the PR was
// closed, no second PR is opened.
func TestGithubPrClosedWhileWaitingForCi(t *testing.T) {
	t.Parallel()
	s := NewScenario(t)
	s.Gh.Set(func() { s.Gh.Pending = true })
	opened := func() (ok bool) { s.Gh.Set(func() { ok = s.Gh.Pr != nil }); return }
	s.UntilTolerant(80, "PR opened", opened)
	s.Gh.Set(func() { s.Gh.Pr.State = "closed" })
	s.UntilTolerant(40, "handed_off", func() bool { return s.Bp() == "handed_off" }) // 40 fake 5s ticks: a few polls, far short of the CI wait bound
	if what := openAskText(s); !strings.Contains(what, "被人工关闭") {
		t.Errorf("ask does not say the PR was closed:\n%s", what)
	}
	if len(s.Gh.Created) != 1 || len(s.Gh.Merges) != 0 {
		t.Errorf("PRs created %d merges %d, want one PR and no merge", len(s.Gh.Created), len(s.Gh.Merges))
	}
}

// test:github-ci-action-required-reaches-owner (D-196, D-266): a workflow run that waits for
// approval in GitHub is neither a pass nor a failure; the requirement hands off at once and
// the ask tells the owner to approve the workflow.
func TestGithubCiActionRequiredReachesOwner(t *testing.T) {
	t.Parallel()
	s := NewScenario(t)
	s.Gh.Set(func() { s.Gh.Plan = func(string, int) CiOutcome { return CiOutcome{Conclusion: "action_required"} } })
	s.UntilTolerant(80, "handed_off", func() bool { return s.Bp() == "handed_off" })
	what := openAskText(s)
	if !strings.Contains(what, "action required") || !strings.Contains(what, "Actions 页面批准") {
		t.Errorf("ask does not tell the owner to approve the workflow:\n%s", what)
	}
	if len(s.Gh.Merges) != 0 {
		t.Errorf("merged %+v despite a run awaiting approval", s.Gh.Merges)
	}
}
