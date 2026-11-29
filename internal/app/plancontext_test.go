package app

import (
	"regexp"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/role/planner"
	"github.com/andrewrong/foreman/internal/spec/model"
	ctxmd "github.com/andrewrong/foreman/internal/stage/context"
)

func accept(id string) model.Acceptance {
	return model.Acceptance{ID: id, EARS: "e " + id, Verify: model.VerifyTest, VerifyDetail: "go test", SandboxOK: true}
}

var jsonBlock = regexp.MustCompile("(?s)```json\n(.*?)\n```")

// D-091 for the planner: context.md states the run id and base version, describes
// every plan.json field, and carries an example that foremand's own validator
// accepts, for the first plan and for a replan; it names no file the session
// cannot read.
func TestPlannerContextSelfContained(t *testing.T) {
	all := model.Spec{Title: "t", Goal: "g"}
	for _, id := range []string{"A1", "A2", "A3", "A4", "A5"} {
		all.Outcome = append(all.Outcome, accept(id))
	}
	first := model.PlanInput{RunID: "r7", SpecVersion: 1, Spec: all, Modules: []string{"resource", "forge"}, Triggers: []string{"submitted"}}
	replan := first
	replan.Steps = []model.PlanStepInfo{
		{ID: "R-foreman-12/S1", Type: "build", State: "done", Acceptance: []string{"A1", "A4"}, Merged: true},
		{ID: "R-foreman-12/S2", Type: "build", State: "queued", Acceptance: []string{"A2", "A3"}},
		{ID: "R-foreman-12/S3", Type: "build", State: "waiting", Acceptance: []string{"A5"}},
	}
	for name, in := range map[string]model.PlanInput{"first plan": first, "replan": replan} {
		out := ctxmd.RenderPlanner(in)
		for _, want := range []string{"`run_id` = `r7`", "`base_spec_version` = `1`", "`schema_version`", "`spec_patch`", "`temp_id`", "`depends_on`", "PV-2", "may only name these modules: resource, forge"} {
			if !strings.Contains(out, want) {
				t.Errorf("%s: context.md lacks %q", name, want)
			}
		}
		m := jsonBlock.FindAllStringSubmatch(out, -1)
		if len(m) != 2 { // the Spec and the example
			t.Fatalf("%s: %d json blocks in context.md, want the Spec and one example", name, len(m))
		}
		if _, err := planner.Judge([]byte(m[1][1]), in); err != nil {
			t.Errorf("%s: the example in context.md is rejected by the validator: %v\n%s", name, err, m[1][1])
		}
		for _, ref := range regexp.MustCompile(`[A-Za-z0-9_./-]+\.(?:md|yaml|json|toml|txt)\b`).FindAllString(out+ctxmd.PlannerPrompt(), -1) {
			if ref != "context.md" && ref != "plan.json" {
				t.Errorf("%s: refers to %s, which the session cannot read", name, ref)
			}
		}
	}
}
