package sched

import (
	"context"
	"strings"
	"sync"
	"testing"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/pipeline/state"
	"github.com/andrewrong/foreman/internal/spec/model"
)

// holdCheck is an L0 run that ends when the test lets it (release), or when its
// context ends (the timeout or a cancel).
type holdCheck struct {
	mu      sync.Mutex
	calls   int
	started chan struct{} // one value per call
	release chan struct{}
	result  model.Event
	err     error
	killed  bool // the run saw its context end
}

func newHoldCheck(res model.Event, err error) *holdCheck {
	return &holdCheck{started: make(chan struct{}, 8), release: make(chan struct{}), result: res, err: err}
}

func (h *holdCheck) Run(ctx context.Context, _ CheckJob) (model.Event, error) {
	h.mu.Lock()
	h.calls++
	h.mu.Unlock()
	h.started <- struct{}{}
	select {
	case <-h.release:
		return h.result, h.err
	case <-ctx.Done():
		h.mu.Lock()
		h.killed = true
		h.mu.Unlock()
		return model.Event{}, ctx.Err()
	}
}

func (h *holdCheck) callCount() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.calls
}

// asyncCheckEnv is checkEnv with the real background run (not inline), and a second
// requirement whose step is waiting for dependencies that are none: dispatch moves
// it on in any Tick that is not held up.
func asyncCheckEnv(t *testing.T, chk CheckStage) *Scheduler {
	t.Helper()
	s, _ := checkEnv(t, chk)
	s.d.Spawn = nil
	ctx := context.Background()
	req := model.Requirement{ID: "R-a-2", Kind: "feature", Source: "owner", Priority: "P2", SpecVersion: 1, Branch: "b2", Size: "s", Status: "submitted"}
	if err := state.InsertRequirement(ctx, s.d.DB, req); err != nil {
		t.Fatal(err)
	}
	step := model.Step{ID: "R-a-2/S1", ReqID: "R-a-2", Type: "build", Goal: "g", State: "waiting", Reason: "deps"}
	if err := state.InsertStep(ctx, s.d.DB, s.d.Clock, step); err != nil {
		t.Fatal(err)
	}
	return s
}

// test:check-does-not-block-tick (D-202): an L0 run in progress does not hold the Tick.
// Another requirement's step advances in the same Tick, a later Tick leaves the run
// alone (it is started once), and once it has ended the next Tick applies its result.
func TestCheckDoesNotBlockTick(t *testing.T) {
	chk := newHoldCheck(model.Event{Name: model.EventCheckPass, Head: "h1"}, nil)
	s := asyncCheckEnv(t, chk)
	ctx := context.Background()
	if _, err := s.Tick(ctx); err != nil { // returns while the check is held
		t.Fatal(err)
	}
	<-chk.started
	if st, reason := stepRowOf(t, s, "R-a-2/S1"); st == "waiting" && reason == "deps" {
		t.Fatalf("R-a-2/S1 is still waiting/deps: the Tick did not go past the L0 run")
	}
	if st, _ := stepRowOf(t, s, "R-a-1/S1"); st != "running" {
		t.Fatalf("R-a-1/S1 is %s, want running while its check runs", st)
	}
	for i := 0; i < 3; i++ {
		if _, err := s.Tick(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if n := chk.callCount(); n != 1 {
		t.Fatalf("the check was started %d times, want once", n)
	}
	close(chk.release)
	s.WaitChecks()
	if _, err := s.Tick(ctx); err != nil {
		t.Fatal(err)
	}
	if st, _ := stepRowOf(t, s, "R-a-1/S1"); st != "queued" {
		t.Fatalf("R-a-1/S1 is %s after the result was collected, want queued", st)
	}
}

// test:check-result-same-transitions (D-202): the result of a background L0 run, collected
// on a later Tick, moves the step exactly as the same result did when the run was part of
// the Tick: pass, fail and a handler error.
func TestCheckResultSameTransitions(t *testing.T) {
	for _, tc := range []struct {
		name string
		ev   model.Event
		err  error
	}{
		{"pass", model.Event{Name: model.EventCheckPass, Head: "h1"}, nil},
		{"fail", model.Event{Name: model.EventCheckFail, LogTail: "FAIL pkg"}, nil},
		{"error", model.Event{}, context.DeadlineExceeded},
	} {
		var got [2][2]string
		for i, inline := range []bool{true, false} {
			var spawned []func()
			chk := newHoldCheck(tc.ev, tc.err)
			close(chk.release)
			s, _ := checkEnv(t, chk)
			if !inline {
				// The run is held back until the first Tick has returned: with a free
				// goroutine it may end first and that Tick would collect its result
				// (and the next one dispatch the queued step on), which is a timing
				// the test must not depend on.
				s.d.Spawn = func(f func()) { spawned = append(spawned, f) }
			}
			_, _ = s.Tick(context.Background())
			if !inline { // the result is collected by the Tick after the run ended
				for _, f := range spawned {
					f()
				}
				_, _ = s.Tick(context.Background())
			}
			got[i][0], got[i][1] = stepRowOf(t, s, "R-a-1/S1")
			if n := tickErrorsOf(t, s); n > 1 {
				t.Fatalf("%s: tick_errors = %d", tc.name, n)
			}
		}
		if got[0] != got[1] {
			t.Fatalf("%s: step after the run inside the Tick is %v, after a later Tick %v", tc.name, got[0], got[1])
		}
	}
}

// test:check-timeout-kills-run (D-202): a background L0 run is cancelled (its process group
// killed) when checkTimeout passes on the injected clock, and the timeout is a counted
// handler error on the Tick that collects it.
func TestCheckTimeoutKillsRun(t *testing.T) {
	chk := newHoldCheck(model.Event{}, nil)
	s := asyncCheckEnv(t, chk)
	ctx := context.Background()
	if _, err := s.Tick(ctx); err != nil {
		t.Fatal(err)
	}
	<-chk.started
	s.d.Clock.(*clock.Fake).Advance(checkTimeout)
	s.WaitChecks()
	chk.mu.Lock()
	killed := chk.killed
	chk.mu.Unlock()
	if !killed {
		t.Fatal("the run was not cancelled at the timeout")
	}
	_, err := s.Tick(ctx)
	if err == nil || !strings.Contains(err.Error(), "handler timed out after 1h0m0s") {
		t.Fatalf("Tick error = %v, want the timeout", err)
	}
	if n := tickErrorsOf(t, s); n != 1 {
		t.Fatalf("tick_errors = %d, want the timeout counted once", n)
	}
}

// test:check-survives-restart (D-202): a daemon that starts while a step is running(check)
// has no handle on the run of its predecessor; it starts the L0 run again from the step's
// inputs and ingests that result, with the step's lease adopted as recover.Startup does.
func TestCheckSurvivesRestart(t *testing.T) {
	chk := newHoldCheck(model.Event{Name: model.EventCheckPass, Head: "h1"}, nil)
	s1 := asyncCheckEnv(t, chk)
	ctx := context.Background()
	if _, err := s1.Tick(ctx); err != nil {
		t.Fatal(err)
	}
	<-chk.started
	s2, err := New(s1.d) // the restart: same stores, nothing in memory
	if err != nil {
		t.Fatal(err)
	}
	s2.AdoptLeases(s1.leases)
	if _, err := s2.Tick(ctx); err != nil {
		t.Fatal(err)
	}
	<-chk.started
	if n := chk.callCount(); n != 2 {
		t.Fatalf("the check ran %d times, want the predecessor's and one started again", n)
	}
	close(chk.release)
	s1.WaitChecks()
	s2.WaitChecks()
	if _, err := s2.Tick(ctx); err != nil {
		t.Fatal(err)
	}
	if st, _ := stepRowOf(t, s2, "R-a-1/S1"); st != "queued" {
		t.Fatalf("R-a-1/S1 is %s, want queued", st)
	}
}
