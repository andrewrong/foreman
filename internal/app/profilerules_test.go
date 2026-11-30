package app

import (
	"os"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/config/schema"
	"github.com/andrewrong/foreman/internal/pipeline/sched"
	"github.com/andrewrong/foreman/internal/spec/model"
	ctxmd "github.com/andrewrong/foreman/internal/stage/context"
)

// D-020: context.md carries the short rules of the languages whose files the
// step changed, each once; before any file is known (the first coder Run) it
// carries those of the project's roots; the reviewer's form carries none.
func TestContextCarriesRulesOfTouchedLanguages(t *testing.T) {
	t.Parallel()
	ps, err := schema.LoadProfiles(os.DirFS("../../profiles"))
	if err != nil {
		t.Fatal(err)
	}
	det := model.Detect(ps, []string{"go.mod", "main.go", "web/package.json", "web/tsconfig.json", "web/a.ts", "py/pyproject.toml", "py/a.py"}, "")
	render := func(role string, changed []string) string {
		in := ctxmd.Input{Role: role, StepID: "r/S1", Goal: "g", Rules: ctxmd.LanguageRules(ps, det.Roots, changed)}
		return ctxmd.Render(in)
	}
	cases := []struct {
		name    string
		changed []string
		has     []string
		hasNot  []string
	}{
		{"typescript only", []string{"web/a.ts", "README.md"}, []string{"### TypeScript rules"}, []string{"### Go rules", "### Python rules"}},
		{"go and python", []string{"main.go", "py/a.py", "py/b.py"}, []string{"### Go rules", "### Python rules"}, []string{"### TypeScript rules"}},
		{"generated file", []string{"web/types.d.ts"}, nil, []string{"### Go rules", "### TypeScript rules", "### Python rules"}},
		{"nothing known yet", nil, []string{"### Go rules", "### TypeScript rules", "### Python rules"}, nil},
	}
	for _, c := range cases {
		out := render("coder", c.changed)
		for _, s := range c.has {
			if strings.Count(out, s) != 1 {
				t.Errorf("%s: %q appears %d times, want once", c.name, s, strings.Count(out, s))
			}
		}
		for _, s := range c.hasNot {
			if strings.Contains(out, s) {
				t.Errorf("%s: context has %q", c.name, s)
			}
		}
	}
	if out := render("reviewer", []string{"main.go"}); strings.Contains(out, "### Go rules") {
		t.Errorf("the reviewer's context must not carry language rules:\n%s", out)
	}
}

// The scheduler's job reaches context.md through sessionStage.rules.
func TestSessionStageRendersRules(t *testing.T) {
	t.Parallel()
	s := sessionStage{rules: func(sched.SessionJob) []string { return []string{"### Go rules\n\n- be kind"} }}
	req := s.request(sched.SessionJob{RunID: "r1", StepID: "r/S1", Role: "coder", Brief: sched.Brief{Role: "coder", StepID: "r/S1", Goal: "g"}})
	if !strings.Contains(req.Context, "## Language rules\n\n### Go rules\n\n- be kind") {
		t.Errorf("context lacks the rules:\n%s", req.Context)
	}
}
