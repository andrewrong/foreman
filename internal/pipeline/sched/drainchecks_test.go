package sched

import (
	"context"
	"errors"
	"testing"

	"github.com/andrewrong/foreman/internal/pipeline/state"
	"github.com/andrewrong/foreman/internal/spec/model"
)

// resultCheck is an L0 stage that ends with a fixed result when its run is released.
type resultCheck struct {
	ev     model.Event
	err    error
	starts int
}

func (c *resultCheck) Run(context.Context, CheckJob) (model.Event, error) {
	c.starts++
	return c.ev, c.err
}

// checkEnv is a scheduler with a blueprint requirement in checking whose pending
// check Run exists. exec drives that Run the way the blueprint executor does;
// queued holds the L0 runs started and not yet finished (the test ends them).
func checkEnv(t *testing.T, stage *resultCheck) (s *Scheduler, drain, breaker *bool, queued *[]func(), exec func() (*model.Event, error)) {
	t.Helper()
	p := newTestProject().project("a")
	p.Check = stage
	s, _ = multiEnv(t, p)
	drain, breaker, queued = new(bool), new(bool), new([]func())
	s.d.Halted = func() bool { return *drain || *breaker }
	s.d.Breaker = func() bool { return *breaker }
	s.d.Spawn = func(f func()) { *queued = append(*queued, f) }
	ctx := context.Background()
	req := model.Requirement{ID: "R-a-1", Kind: model.KindFeature, Source: model.SourceOwner, Priority: model.P2, Flow: model.FlowBlueprint,
		SpecVersion: 1, Branch: "foreman/R-a-1", Hold: model.HoldNone, Status: model.StatusSubmitted, Size: model.SizeS,
		Spec: model.Spec{Title: "t", Goal: "g"}}
	if err := state.InsertRequirement(ctx, s.d.DB, req); err != nil {
		t.Fatal(err)
	}
	execSQL(t, s, `INSERT INTO runs (id, req_id, step_id, role, status, scope, spec_version, dir, config_rev, input, started_at)
		VALUES ('c1', 'R-a-1', NULL, 'check', 'pending', 'requirement', 1, ?, 0, '{}', '2026-11-01T00:00:00.000000000Z')`, s.runDir("c1"))
	exec = func() (*model.Event, error) { return BPHost{s}.Exec(ctx, "R-a-1", "c1", "checking") }
	return
}

func finish(queued *[]func()) {
	for _, f := range *queued {
		f()
	}
	*queued = nil
}

// test:drain-collects-finished-check (D-533): a check that was executing when
// the drain began, and ends during it, is collected by the next Tick exactly as
// outside a drain: pass, fail and infra failure reach the executor as the same
// event or error, so the Run ends instead of waiting out the drain limit.
func TestDrainCollectsFinishedCheck(t *testing.T) {
	cases := []struct {
		name string
		ev   model.Event
		err  error
	}{
		{"pass", model.Event{Name: model.EventCheckPass, Note: "all green"}, nil},
		{"fail", model.Event{Name: model.EventCheckFail, Detail: "go test failed"}, nil},
		{"infra", model.Event{}, errors.New("sandbox gone")},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			stage := &resultCheck{ev: c.ev, err: c.err}
			s, drain, _, queued, exec := checkEnv(t, stage)
			if ev, err := exec(); ev != nil || err != nil || len(*queued) != 1 {
				t.Fatalf("first Tick: %v %v with %d checks started, want the check started and nothing to report", ev, err, len(*queued))
			}
			if _, status, _ := runOf(t, s, "R-a-1"); status != "running" {
				t.Fatalf("check Run is %s, want running", status)
			}
			*drain = true
			finish(queued)
			ev, err := exec()
			if c.err != nil {
				if err == nil || err.Error() != c.err.Error() || ev != nil {
					t.Fatalf("drain Tick: %v %v, want the check's error %q", ev, err, c.err)
				}
			} else if err != nil || ev == nil || ev.Name != c.ev.Name || ev.Detail != c.ev.Detail || ev.Note != c.ev.Note {
				t.Fatalf("drain Tick: %+v %v, want the check's own event %+v", ev, err, c.ev)
			}
			if stage.starts != 1 {
				t.Fatalf("check started %d times, want once", stage.starts)
			}
		})
	}
}

// test:drain-starts-no-new-check (D-533): during a drain a check that has not
// started does not start, and its Run stays pending (a drain waits for running
// Runs); after the drain it starts.
func TestDrainStartsNoNewCheck(t *testing.T) {
	stage := &resultCheck{ev: model.Event{Name: model.EventCheckPass}}
	s, drain, _, queued, exec := checkEnv(t, stage)
	*drain = true
	for i := 0; i < 2; i++ {
		if ev, err := exec(); ev != nil || err != nil {
			t.Fatalf("drain Tick: %v %v, want nothing", ev, err)
		}
	}
	if _, status, _ := runOf(t, s, "R-a-1"); status != "pending" || len(*queued) != 0 || stage.starts != 0 {
		t.Fatalf("held check: Run %s, %d started, %d runs, want pending and nothing started", status, len(*queued), stage.starts)
	}
	*drain = false
	if _, err := exec(); err != nil || len(*queued) != 1 {
		t.Fatalf("after the drain: %v, %d started, want the check started", err, len(*queued))
	}
}

// test:breaker-holds-finished-check (D-533, D-110 1): the open breaker keeps its
// present behaviour: a finished check is not collected until the breaker closes.
func TestBreakerHoldsFinishedCheck(t *testing.T) {
	stage := &resultCheck{ev: model.Event{Name: model.EventCheckPass}}
	_, _, breaker, queued, exec := checkEnv(t, stage)
	if _, err := exec(); err != nil {
		t.Fatal(err)
	}
	*breaker = true
	finish(queued)
	if ev, err := exec(); ev != nil || err != nil {
		t.Fatalf("breaker open: %v %v, want the result left uncollected", ev, err)
	}
	*breaker = false
	if ev, err := exec(); err != nil || ev == nil || ev.Name != model.EventCheckPass {
		t.Fatalf("breaker closed: %v %v, want the pass collected", ev, err)
	}
}
