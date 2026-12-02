package sched

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/pipeline/state"
	"github.com/andrewrong/foreman/internal/spec/model"
)

type erringCheck struct{ errs []error }

func (c *erringCheck) Run(context.Context, CheckJob) (model.Event, error) {
	err := c.errs[0]
	if len(c.errs) > 1 {
		c.errs = c.errs[1:]
	}
	return model.Event{}, err
}

// checkEnv is a scheduler with one check step running whose Run is recorded.
func checkEnv(t *testing.T, chk CheckStage) (*Scheduler, *[]RunFailure) {
	t.Helper()
	tp := newTestProject()
	p := tp.project("a")
	p.Check = chk
	s, _ := multiEnv(t, p)
	var failed []RunFailure
	s.d.Watch.Failed = func(_ context.Context, f RunFailure) { failed = append(failed, f) }
	ctx := context.Background()
	req := model.Requirement{ID: "R-a-1", Kind: "feature", Source: "owner", Priority: "P2", SpecVersion: 1, Branch: "b", Size: "s", Status: "submitted"}
	if err := state.InsertRequirement(ctx, s.d.DB, req); err != nil {
		t.Fatal(err)
	}
	step := model.Step{ID: "R-a-1/S1", ReqID: "R-a-1", Type: "build", Goal: "g", State: "running", Stage: "check"}
	if err := state.InsertStep(ctx, s.d.DB, s.d.Clock, step); err != nil {
		t.Fatal(err)
	}
	execSQL(t, s, `INSERT INTO runs (id, req_id, step_id, role, status, spec_version, dir, config_rev, started_at)
		VALUES ('rc1', 'R-a-1', 'R-a-1/S1', 'check', 'pending', 1, 'd', 1, '2026-11-28T09:57:00.000000000Z')`)
	return s, &failed
}

// test:repeated-tick-error-ends-the-run (D-149): a check step whose Tick fails
// twice in a row with the same error ends its Run and, the error being
// deterministic, stops in a hold for the owner (D-193), with the error in the
// event, instead of staying running; a
// different error in between, or a good Tick, starts the count over. The
// cases are a missing tool and an unrelated error.
func TestRepeatedTickErrorEndsTheRun(t *testing.T) {
	for _, msg := range []string{
		"toolchain: python@3.12.16 is declared in mise.toml but not installed; run `mise install` and retry",
		"check: export checkout: disk quota exceeded",
	} {
		first, other := errors.New(msg), errors.New("something else: broke")
		s, failed := checkEnv(t, &erringCheck{errs: []error{first, other, first, first}})
		ctx := context.Background()
		for i, wantErr := range []bool{true, true, true} {
			if _, err := s.Tick(ctx); (err != nil) != wantErr {
				t.Fatalf("%q tick %d: err %v", msg, i, err)
			}
			if st, _ := stepRowOf(t, s, "R-a-1/S1"); st != "running" {
				t.Fatalf("%q tick %d: step is %s, want running (count restarted by a different error)", msg, i, st)
			}
		}
		if _, err := s.Tick(ctx); err != nil {
			t.Fatalf("%q: the second identical error was still raised: %v", msg, err)
		}
		st, reason := stepRowOf(t, s, "R-a-1/S1")
		if st != "waiting" || reason != "hold" {
			t.Fatalf("%q: step is %s/%s, want waiting/hold", msg, st, reason)
		}
		if _, status, _ := runOf(t, s, "R-a-1/S1"); status == "running" || status == "pending" {
			t.Fatalf("%q: the Run is %s, want it ended", msg, status)
		}
		if len(*failed) != 1 || !strings.HasPrefix((*failed)[0].Detail, model.TickErrorPrefix) || !strings.Contains((*failed)[0].Detail, msg[:20]) {
			t.Fatalf("%q: failure reports %+v", msg, *failed)
		}
	}
}
