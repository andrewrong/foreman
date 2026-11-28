package planner

import (
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/spec/model"
)

func acc(id string) model.Acceptance {
	return model.Acceptance{ID: id, EARS: "e " + id, Verify: model.VerifyTest, VerifyDetail: "go test", SandboxOK: true}
}

// input is a requirement with outcomes A1 and A2 in modules calc and forge and
// the given steps.
func input(steps ...model.PlanStepInfo) model.PlanInput {
	return model.PlanInput{RunID: "r7", SpecVersion: 1, Modules: []string{"calc", "forge"}, Steps: steps,
		Spec: model.Spec{Title: "t", Goal: "g", Outcome: []model.Acceptance{acc("A1"), acc("A2")}}}
}

func step(id, state string, acceptance ...string) model.PlanStepInfo {
	return model.PlanStepInfo{ID: id, Type: "build", Goal: "g", State: state, Acceptance: acceptance, Touches: []string{"calc"}}
}

const head = `{"schema_version":1,"run_id":"r7","base_spec_version":1,`

func add(temp, goal string, acceptance, deps string) string {
	return `{"op":"add","temp_id":"` + temp + `","type":"build","goal":"` + goal + `","acceptance":` + acceptance + `,"touches":["calc"],"depends_on":` + deps + `}`
}

// test:planner-plan-validation: the validator accepts a plan that follows the
// protocol and refuses, naming the rule, one that breaks PV-1 (every open step
// exactly once), PV-2 (every outcome covered), PV-3 (references), PV-5 (modules),
// PV-6 (first plan only adds), PV-7 (sandbox_ok) or PV-8 (changed outcomes).
func TestPlannerPlanValidation(t *testing.T) {
	open := input(step("S1", "done", "A1"), step("S2", "queued", "A2"), step("S3", "waiting", "A2"))
	first := input()
	twoAdds := head + `"steps":[` + add("N1", "first", `["A1"]`, `[]`) + `,` + add("N2", "second", `["A2"]`, `["N1"]`) + `]}`
	patched := func(outcome string) string {
		return head + `"spec_patch":{"outcome":` + outcome + `},"steps":[{"op":"keep","id":"S2"},{"op":"keep","id":"S3"}]}`
	}
	a1 := `{"id":"A1","ears":"e A1","verify":"test","verify_detail":"go test","sandbox_ok":true}`
	cases := []struct {
		name, plan string
		in         model.PlanInput
		want       string // "" = accepted
	}{
		{"first plan", twoAdds, first, ""},
		{"replan keeps and adds", head + `"steps":[{"op":"keep","id":"S2"},{"op":"drop","id":"S3","reason":"merged into S2"},` + add("N1", "more", `["A1"]`, `["S2"]`) + `]}`, open, ""},
		{"schema version", strings.Replace(twoAdds, `"schema_version":1`, `"schema_version":2`, 1), first, "schema_version 2"},
		{"run id", strings.Replace(twoAdds, `"r7"`, `"r8"`, 1), first, `run_id "r8"`},
		{"base version", strings.Replace(twoAdds, `"base_spec_version":1`, `"base_spec_version":3`, 1), first, "base_spec_version 3"},
		{"unknown field", strings.Replace(twoAdds, `"steps"`, `"extra":1,"steps"`, 1), first, "unknown field"},
		{"goal may not be patched", head + `"spec_patch":{"goal":"x"},"steps":[]}`, first, "unknown field"},
		{"trailing data", twoAdds + `{}`, first, "trailing data"},
		{"PV-2", head + `"steps":[` + add("N1", "first", `["A1"]`, `[]`) + `]}`, first, "PV-2: outcome A2"},
		{"PV-1 missing step", head + `"steps":[{"op":"keep","id":"S2"}]}`, open, "PV-1: step S3"},
		{"PV-1 twice", head + `"steps":[{"op":"keep","id":"S2"},{"op":"keep","id":"S2"},{"op":"keep","id":"S3"}]}`, open, "appears twice"},
		{"PV-1 done step", head + `"steps":[{"op":"keep","id":"S1"},{"op":"keep","id":"S2"},{"op":"keep","id":"S3"}]}`, open, "S1 is done"},
		{"PV-3 unknown dependency", head + `"steps":[` + add("N1", "first", `["A1","A2"]`, `["S9"]`) + `]}`, first, "PV-3"},
		{"PV-3 dropped dependency", head + `"steps":[{"op":"keep","id":"S2"},{"op":"drop","id":"S3","reason":"x"},` + add("N1", "g", `["A1"]`, `["S3"]`) + `]}`, open, "PV-3"},
		{"PV-5", strings.Replace(twoAdds, `"touches":["calc"]`, `"touches":["nowhere"]`, 1), first, `PV-5`},
		{"PV-6", head + `"steps":[{"op":"keep","id":"S2"}]}`, first, "PV-6"},
		{"PV-7", head + `"spec_patch":{"outcome":[` + a1 + `,{"id":"A2","ears":"e","verify":"test","verify_detail":"d","sandbox_ok":false}]},"steps":[{"op":"keep","id":"S3"}]}`, open, "PV-7: outcome A2"},
		{"PV-8", patched(`[` + strings.Replace(a1, `"id":"A1"`, `"id":"A2"`, 1) + `,` + a1 + `]`), open, "PV-8"},
		{"unknown acceptance", strings.Replace(twoAdds, `["A2"]`, `["A9"]`, 1), first, `"A9"`},
		{"goal too long", strings.Replace(twoAdds, `"first"`, `"`+strings.Repeat("x", 301)+`"`, 1), first, "goal must be 1 to 300"},
		{"temp id", strings.Replace(twoAdds, `"N2"`, `"N1"`, 1), first, "used twice"},
		{"update needs a reason", head + `"steps":[{"op":"keep","id":"S3"},{"op":"update","id":"S2","goal":"g","acceptance":["A1","A2"],"touches":["calc"]}]}`, open, "reason is required"},
		{"integrate is not planned", head + `"steps":[{"op":"keep","id":"S2"},{"op":"keep","id":"S3"},{"op":"keep","id":"I"}]}`,
			input(step("S2", "queued", "A1", "A2"), step("S3", "queued", "A1"), model.PlanStepInfo{ID: "I", Type: "integrate", State: "queued"}), "created by foremand"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			plan, err := Judge([]byte(c.plan), c.in)
			if c.want == "" {
				if err != nil || plan == nil || plan.RunID != "r7" {
					t.Fatalf("rejected a valid plan: %v", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("error %v, want one containing %q", err, c.want)
			}
		})
	}
}

// Finish turns what a session left into the planner's event: a valid plan is
// planner_ok carrying it; a broken or invalid plan is bad_result with the reason,
// never planner_ok; no plan at all keeps the event of the session's end.
func TestPlannerFinishEvents(t *testing.T) {
	in := input()
	good := head + `"steps":[` + add("N1", "first", `["A1","A2"]`, `[]`) + `]}`
	ended := model.Event{Name: model.EventInfra, Detail: "session exited with code 3", Usage: model.Usage{Known: true, Turns: 4}}
	cases := []struct {
		name string
		raw  []byte
		want string
		why  string
	}{
		{"valid plan", []byte(good), model.EventPlannerOK, ""},
		{"invalid plan", []byte(head + `"steps":[]}`), model.EventBadResult, "PV-2"},
		{"no plan", nil, model.EventInfra, "code 3"},
	}
	for _, c := range cases {
		ev := Finish(c.raw, ended, in)
		if ev.Name != c.want || !strings.Contains(ev.Detail, c.why) || (c.want == model.EventPlannerOK) != (ev.Plan != nil) || ev.Usage.Turns != 4 {
			t.Errorf("%s: event %q (%s) plan %v usage %+v, want %q containing %q with the usage kept", c.name, ev.Name, ev.Detail, ev.Plan != nil, ev.Usage, c.want, c.why)
		}
	}
}
