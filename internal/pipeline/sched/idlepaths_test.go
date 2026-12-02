package sched

import (
	"context"
	"testing"

	"github.com/andrewrong/foreman/internal/pipeline/recover"
	"github.com/andrewrong/foreman/internal/resource/gate"
)

// flakyIntegrate fails while failing is set and otherwise returns an empty result: the CI poll
// was not due, nothing was asked of the forge.
type flakyIntegrate struct {
	err     error
	failing *bool
}

func (f flakyIntegrate) Run(context.Context, IntegrateJob) (IntegrateResult, error) {
	if *f.failing {
		return IntegrateResult{}, f.err
	}
	return IntegrateResult{}, nil
}

// flakyPids is a recover.Procs whose ReadPid fails while failing is set: the session drivers of
// code and review fail on it before they start anything.
type flakyPids struct {
	noPids
	err     error
	failing *bool
}

func (p flakyPids) ReadPid(dir string) (recover.PidFile, bool, error) {
	if *p.failing {
		return recover.PidFile{}, false, p.err
	}
	return p.noPids.ReadPid(dir)
}

// fillSlots takes n leases on resource for another requirement and returns a function that gives them back.
func fillSlots(t *testing.T, s *Scheduler, resource string, n int) func() {
	t.Helper()
	var held []*gate.Lease
	for i := 0; i < n; i++ {
		dec, err := s.d.Gate.Acquire(context.Background(), gate.Demand{Items: []gate.Item{{Resource: resource, Amount: 1}},
			Priority: gate.P2, Caller: gate.Caller{Project: "a", RequirementID: "R-other", StepID: "R-other/S1", Role: "coder"}})
		if err != nil || !dec.Allowed() {
			t.Fatalf("could not fill %s: %v %+v", resource, err, dec)
		}
		held = append(held, dec.Lease)
	}
	return func() {
		for _, l := range held {
			if err := s.settle(context.Background(), l); err != nil {
				t.Fatal(err)
			}
		}
	}
}

// test:idle-tick-keeps-error-count (D-193): for the check, integrate, code and review handlers,
// reconcileStep with an error, then a Tick that only waited (no lease from the Gate, or no poll
// due), then the same error again: the waiting Tick is not progress, so the count is 2 and the
// step stops in a hold; a Tick that waited did not start the count over.
type idleCase struct {
	name, typ, state, stage, reason, role string
	slot                                  string // the resource the waiting Tick lacks; empty: no poll is due
	slots                                 int
}

func TestIdleTickKeepsErrorCount(t *testing.T) {
	cases := []idleCase{
		{"check", "build", "running", "check", "", "check", "local/slots/l0-check", 2},
		{"integrate", "integrate", "waiting", "check", "ci", "ci_watch", "", 0},
		{"code", "build", "running", "code", "", "coder", "local/slots/session", 1},
		{"review", "build", "running", "review", "", "reviewer", "local/slots/session", 1},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) { runIdleCase(t, c) })
	}
}

func runIdleCase(t *testing.T, c idleCase) {
	ctx := context.Background()
	failing := true
	errBoom := httpErr{422, "Validation Failed"}
	ec := errCase{typ: c.typ, state: c.state, stage: c.stage, reason: c.reason, role: c.role,
		project: func(tp testProject, err error) Project {
			p := tp.project("a")
			p.Check = &erringCheck{errs: []error{err}}
			p.Integrate = flakyIntegrate{err, &failing}
			return p
		}}
	s := errEnv(t, ec, errBoom)
	s.d.Procs = flakyPids{err: errBoom, failing: &failing}
	if c.stage == "code" { // the code handler fails in the workspace before it reads the pid file
		s.pj("R-a-1").Workspace = &errWorkspace{err: errBoom}
	}
	if _, err := s.Tick(ctx); err == nil {
		t.Fatal("the first error was not reported")
	}
	if n := detErrorsOf(t, s); n != 1 {
		t.Fatalf("det_errors = %d after one error, want 1", n)
	}
	if l := s.takeLease("R-a-1/S1"); l != nil { // the step gives its lease back; the Gate then has none to give
		if err := s.settle(ctx, l); err != nil {
			t.Fatal(err)
		}
	}
	release := func() {}
	if c.slots > 0 {
		release = fillSlots(t, s, c.slot, c.slots)
	}
	if c.slots == 0 {
		failing = false // the integrate poll is not due: the handler returns nothing
	}
	if _, err := s.Tick(ctx); err != nil {
		t.Fatalf("waiting Tick: %v", err)
	}
	failing = true
	if n := detErrorsOf(t, s); n != 1 {
		t.Fatalf("a Tick that only waited reset det_errors to %d, want 1", n)
	}
	release()
	if _, err := s.Tick(ctx); err != nil {
		t.Fatalf("the second identical error was still raised: %v", err)
	}
	if st, reason := stepRowOf(t, s, "R-a-1/S1"); st != "waiting" || reason != "hold" {
		t.Fatalf("step is %s/%s, want waiting/hold", st, reason)
	}
	if n := notices(t, s, "hold_notice"); n != 1 {
		t.Fatalf("%d hold notices, want exactly one", n)
	}
}
