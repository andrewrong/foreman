package app

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/andrewrong/foreman/internal/harness/api"
	"github.com/andrewrong/foreman/prompts"
)

// D-245: skills.yaml is the registry and prompts/skills holds the bodies. For the
// roles the pipeline injects skills into, every skill the registry gives the role
// whose body is embedded is injected, and nothing is injected beyond the registry.
func TestSkillBodiesMatchRegistry(t *testing.T) {
	t.Parallel()
	raw, err := os.ReadFile(filepath.Join("..", "..", "spec", "design", "skills.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	cat, err := api.ParseCatalog(raw)
	if err != nil {
		t.Fatal(err)
	}
	for _, role := range []api.Role{api.RoleIntake, api.RoleCoder, api.RoleReviewer} {
		for _, kind := range []string{"feature", "bug"} {
			plan, err := cat.Plan(role, api.PlanInput{ReqKind: kind, StepType: "code"})
			if err != nil {
				t.Fatal(err)
			}
			compareSkills(t, string(role)+"/"+kind, plan.Skills, prompts.SkillsFor(string(role), kind))
		}
	}
	// D-282: the coder writes its own tests, so it always gets tdd; diagnosing-bugs only for bugs.
	names := func(kind string) map[string]bool {
		m := map[string]bool{}
		for _, s := range prompts.SkillsFor("coder", kind) {
			m[s.Name] = true
		}
		return m
	}
	if f := names("feature"); !f["tdd"] || !f["codebase-design"] || f["diagnosing-bugs"] {
		t.Errorf("coder/feature skills = %v, want tdd and codebase-design only", f)
	}
	if b := names("bug"); !b["tdd"] || !b["codebase-design"] || !b["diagnosing-bugs"] {
		t.Errorf("coder/bug skills = %v, want tdd, codebase-design and diagnosing-bugs", b)
	}
}

func compareSkills(t *testing.T, label string, registry []string, injected []prompts.Skill) {
	t.Helper()
	embedded := map[string]bool{}
	for _, n := range prompts.SkillNames() {
		embedded[n] = true
	}
	want := map[string]bool{}
	for _, n := range registry {
		if embedded[n] {
			want[n] = true
		}
	}
	got := map[string]bool{}
	for _, s := range injected {
		got[s.Name] = true
		if !want[s.Name] {
			t.Errorf("%s: SkillsFor injects %s which skills.yaml does not give it", label, s.Name)
		}
	}
	for n := range want {
		if !got[n] {
			t.Errorf("%s: registry names %s, its body is embedded but not injected", label, n)
		}
	}
}
