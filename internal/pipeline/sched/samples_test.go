package sched

import (
	"context"
	"testing"

	"github.com/andrewrong/foreman/internal/pipeline/state"
	"github.com/andrewrong/foreman/internal/spec/model"
)

// test:brief-marks-proven-samples (D-666): the brief marks a stored sample as
// proven only when the project's judge passes it; without a judge none is.
func TestBriefMarksProvenSamples(t *testing.T) {
	t.Parallel()
	judge := func(_ string, in model.Input) []string {
		if in.Sample == "old" {
			return []string{"refused"}
		}
		return nil
	}
	for _, c := range []struct {
		name string
		env  LocalEnv
		want []bool
	}{{"judge", LocalEnv{SampleCheck: judge}, []bool{true, false, false}}, {"none", LocalEnv{}, []bool{false, false, false}}} {
		e := newInboxEnv(t)
		e.s.projects, e.s.order = map[string]*Project{"c": {Name: "c", LocalEnv: c.env}}, []string{"c"}
		ctx := context.Background()
		req := model.Requirement{ID: "R-c-1", Kind: "feature", Source: "owner", Priority: "P2", SpecVersion: 1, Branch: "b", Size: "s", Status: "submitted",
			Spec: model.Spec{Inputs: []model.Input{{Name: "new", Sample: "new"}, {Name: "old", Sample: "old"}, {Name: "none", SampleUnavailable: "x"}}}}
		if err := state.InsertRequirement(ctx, e.s.d.DB, req); err != nil {
			t.Fatal(err)
		}
		step := model.Step{ID: "R-c-1/S1", ReqID: "R-c-1", Type: "build", Goal: "g", State: "running", Stage: "code"}
		if err := state.InsertStep(ctx, e.s.d.DB, e.s.d.Clock, step); err != nil {
			t.Fatal(err)
		}
		st, err := e.s.loadStep(ctx, "R-c-1/S1")
		if err != nil {
			t.Fatal(err)
		}
		rq, err := e.s.loadReq(ctx, "R-c-1")
		if err != nil {
			t.Fatal(err)
		}
		b, err := e.s.contextInput(ctx, st, rq, RoleCoder)
		if err != nil {
			t.Fatal(err)
		}
		if len(b.Inputs) != 3 {
			t.Fatalf("%s: inputs %+v", c.name, b.Inputs)
		}
		for i, want := range c.want {
			if b.Inputs[i].Proven != want {
				t.Errorf("%s: %s proven = %v, want %v", c.name, b.Inputs[i].Name, b.Inputs[i].Proven, want)
			}
		}
	}
}
