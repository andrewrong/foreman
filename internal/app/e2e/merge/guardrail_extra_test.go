package merge

import (
	"context"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/app"
	. "github.com/andrewrong/foreman/internal/app/e2e/kit"
	"github.com/andrewrong/foreman/internal/config/schema"
)

// extraScenario runs the merge with the guardrail list the daemon builds for a
// project that declares [guardrails] extra (not the test kit's repo list).
func extraScenario(t *testing.T, extra ...string) *Scenario {
	t.Helper()
	return NewScenarioTuned(t, Seed, func(cfg *app.Config) {
		g, err := app.ProjectGuardrails(schema.Project{Guardrails: schema.Guardrails{Extra: extra}})
		if err != nil {
			t.Fatal(err)
		}
		cfg.Guardrails = g
	})
}

// test:guardrail-extra-holds-merge: a project's extra glob in the real diff holds
// the merge for the owner (hold_guardrail with an ask naming the file), and the
// grant merges it (D-063, D-311).
func TestGuardrailExtraHoldsMerge(t *testing.T) {
	t.Parallel()
	s := extraScenario(t, "cmd/**")
	s.Q.Push("coder", CoderCommits("touch cmd", map[string]string{"cmd/tool/main.go": "package main\n", "sum.go": SumGo, "sum_test.go": SumTst}))
	s.UntilBp(120, "hold_guardrail", "done")
	if s.Bp() != "hold_guardrail" || len(s.Gh.Merges) != 0 {
		t.Fatalf("state %s merges %+v, want hold_guardrail and no merge", s.Bp(), s.Gh.Merges)
	}
	if what := openAskText(s); !strings.Contains(what, "cmd/tool/main.go") {
		t.Errorf("ask does not name the extra-guardrail file:\n%s", what)
	}
	var ask string
	Query(t, s.App, `SELECT id FROM asks WHERE req_id = '`+ReqID+`' AND status = 'open'`, &ask)
	if err := s.App.Sched.Drafts().Blueprint().OwnerAnswer(context.Background(), ReqID, ask, "grant"); err != nil {
		t.Fatal(err)
	}
	s.UntilBp(120, "done")
	if len(s.Gh.Merges) != 1 {
		t.Errorf("merges %+v after the grant, want 1", s.Gh.Merges)
	}
}

// test:guardrail-extra-untouched-merges: a diff that touches none of the project's
// extras merges without asking.
func TestGuardrailExtraUntouchedMerges(t *testing.T) {
	t.Parallel()
	s := extraScenario(t, "cmd/**")
	s.Q.Push("coder", CoderCommits("plain change", map[string]string{"sum.go": SumGo, "sum_test.go": SumTst}))
	s.UntilBp(120, "hold_guardrail", "done")
	if s.Bp() != "done" || len(s.Gh.Merges) != 1 {
		t.Fatalf("state %s merges %+v, want done and one merge", s.Bp(), s.Gh.Merges)
	}
}
