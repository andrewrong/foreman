package bpexec

import (
	"testing"

	"github.com/andrewrong/foreman/internal/pipeline/state/blueprint"
	"github.com/andrewrong/foreman/internal/spec/model"
)

// The plan gate's verdict reaches the machine as plan_ok, plan_fail or infra, and
// a refusal keeps the gate's words (D-247).
func TestPlanStageEventMapping(t *testing.T) {
	t.Parallel()
	e := &Exec{}
	cases := []struct {
		in   model.Event
		want string
	}{
		{model.Event{Name: model.EventCheckPass}, "plan_ok"},
		{model.Event{Name: model.EventCheckFail, Detail: "not test files: sum.go", LogTail: "FAIL"}, "plan_fail"},
		{model.Event{Name: model.EventBadResult, Detail: "test_plan required"}, "plan_fail"},
		{model.Event{Name: model.EventInfra, Detail: "sandbox down"}, "infra"},
	}
	for _, c := range cases {
		got, ok := e.eventOf(blueprint.TestPlanning, "", c.in)
		if !ok || got.Name != c.want {
			t.Errorf("%s in test_planning: event %q (ok %v), want %q", c.in.Name, got.Name, ok, c.want)
		}
		if got.Detail != c.in.Detail || got.LogTail != c.in.LogTail {
			t.Errorf("%s: detail %q log %q lost on the way", c.in.Name, got.Detail, got.LogTail)
		}
	}
}
