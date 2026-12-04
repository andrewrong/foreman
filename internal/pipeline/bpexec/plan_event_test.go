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

// test:plan-spec-conflict-event-mapping (D-275): an author's spec_conflict is its
// own event in test_planning, with the author's words; other stages keep theirs.
func TestPlanSpecConflictEventMapping(t *testing.T) {
	t.Parallel()
	e := &Exec{}
	got, ok := e.eventOf(blueprint.TestPlanning, "", model.Event{Name: model.EventSpecConflict, Detail: "already shipped"})
	if !ok || got.Name != "plan_spec_conflict" || got.Detail != "already shipped" {
		t.Errorf("test_planning: %+v (ok %v), want plan_spec_conflict with the detail", got, ok)
	}
	got, ok = e.eventOf(blueprint.Coding, "", model.Event{Name: model.EventSpecConflict})
	if !ok || got.Name != model.EventSpecConflict {
		t.Errorf("coding: %q (ok %v), want spec_conflict unchanged", got.Name, ok)
	}
}

// test:plan-max-turns-event-mapping (D-278): an author that ran out of turns (by
// its turns or by the harness saying so) is plan_max_turns, whether it exited
// clean or not; any other bad result stays plan_fail.
func TestPlanMaxTurnsEventMapping(t *testing.T) {
	t.Parallel()
	e := &Exec{MaxTurns: 50}
	cases := []struct {
		in   model.Event
		want string
	}{
		{model.Event{Name: model.EventBadResult, Detail: "no result", Usage: model.Usage{Turns: 50}}, "plan_max_turns"},
		{model.Event{Name: model.EventInfra, Detail: "exit 1", Usage: model.Usage{Turns: 51}}, "plan_max_turns"},
		{model.Event{Name: model.EventInfra, Detail: "Reached maximum number of turns (30)"}, "plan_max_turns"},
		{model.Event{Name: model.EventBadResult, Detail: "test_plan required", Usage: model.Usage{Turns: 12}}, "plan_fail"},
		{model.Event{Name: model.EventInfra, Detail: "sandbox down", Usage: model.Usage{Turns: 3}}, "infra"},
	}
	for _, c := range cases {
		got, ok := e.eventOf(blueprint.TestPlanning, "", c.in)
		if !ok || got.Name != c.want {
			t.Errorf("%s %q (turns %d): event %q (ok %v), want %q", c.in.Name, c.in.Detail, c.in.Usage.Turns, got.Name, ok, c.want)
		}
	}
}

// test:dispatch-session-names (D-278): an author start names a new author session
// each time; the coder's first session takes the author's last id, so a coder on
// the author's model still continues it (D-273).
func TestDispatchSessionNames(t *testing.T) {
	t.Parallel()
	m := blueprint.New()
	m.Plan, m.State = "pending", blueprint.Queued
	if got := dispatchSessionID("R-1", m); got != "R-1-a1" {
		t.Errorf("first author: %q, want R-1-a1", got)
	}
	m.AuthorSession, m.AuthorStarts = "R-1-a1", 1
	if got := dispatchSessionID("R-1", m); got != "R-1-a2" {
		t.Errorf("author retry: %q, want R-1-a2", got)
	}
	m.AuthorSession, m.AuthorStarts, m.Plan = "R-1-a2", 2, "done"
	if got := dispatchSessionID("R-1", m); got != "R-1-a2" {
		t.Errorf("first coder: %q, want the author's R-1-a2", got)
	}
	m.SessionIDs = []string{"R-1-a2"}
	if got := dispatchSessionID("R-1", m); got != "R-1-s2" {
		t.Errorf("second coder session: %q, want R-1-s2", got)
	}
	m = blueprint.New() // a requirement without a plan stage
	if got := dispatchSessionID("R-1", m); got != "R-1-s1" {
		t.Errorf("no plan: %q, want R-1-s1", got)
	}
}
