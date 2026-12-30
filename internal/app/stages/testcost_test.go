package stages

import (
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/pipeline/sched"
	ctxmd "github.com/andrewrong/foreman/internal/stage/context"
)

// test:test-cost-rule-reaches-sessions (D-695): the coder and the reviewer
// session are both started with the rule on cheap tests, and their context.md
// carries the slow-test notice of the brief.
func TestTestCostRuleReachesSessions(t *testing.T) {
	t.Parallel()
	for role, want := range map[string]struct{ prompt, rule string }{
		sched.RoleCoder:    {ctxmd.CoderPrompt(), "build a binary at most once per package"},
		sched.RoleReviewer: {ctxmd.ReviewerPrompt(), "process starts per test run"},
	} {
		got := Session{Prompt: want.prompt}.request(sched.SessionJob{Role: role, RunID: "r1", RunDir: t.TempDir(), SessionRepo: t.TempDir(),
			Brief: sched.Brief{Role: role, TestTime: "took 100s, median 40s"}})
		if !strings.Contains(got.Prompt, want.rule) {
			t.Errorf("%s session prompt lacks %q", role, want.rule)
		}
		if !strings.Contains(got.Context, "## Test time\n\ntook 100s, median 40s\n") {
			t.Errorf("%s context.md lacks the slow-test notice:\n%s", role, got.Context)
		}
	}
}
