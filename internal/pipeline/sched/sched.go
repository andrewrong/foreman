// Package sched is the scheduler and reconciler driver. Tick does one round:
// wake waiting steps, dispatch queued steps (Gate lease first, then the
// dispatch Transition, RC-2 order), then run the reconciler action of every
// running step (state-machine.yaml reconciler) by calling the stage packages
// and handing the event value they return to state.Transition (MD-7, TX-1).
// There are no goroutines and no timers inside: callers drive Tick, tests
// with a fake clock.
package sched

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/pipeline/lifecycle"
	"github.com/andrewrong/foreman/internal/pipeline/recover"
	rw "github.com/andrewrong/foreman/internal/pipeline/sched/rows"
	"github.com/andrewrong/foreman/internal/pipeline/state"
	"github.com/andrewrong/foreman/internal/resource/gate"
	"github.com/andrewrong/foreman/internal/spec/model"
	"github.com/andrewrong/foreman/internal/store/sqlite"
)

// Deps is everything a Scheduler works with; the composition root builds it.
// Stages, workspace and forge arrive as the interfaces of ports.go.
type Deps struct {
	DB     *sqlite.DB // work.db
	Engine *state.Engine
	Clock  clock.Clock
	Gate   *gate.Gate
	Meters interface { // only checked for presence; *meter.Store from the composition root
		Refresh(ctx context.Context, resource string) error
	}
	Home string // FOREMAN_HOME, absolute and short (RunTmp <= 70 bytes)
	// TmpRoot is the directory of the per-Run short TMPDIRs (D-102); empty
	// leaves them alone.
	TmpRoot string
	// Project and the project-bound fields below (Slots, Forge, Workspace,
	// Code ... Merge) describe the first project; Projects adds more (D-100).
	Project string
	Slots   Slots
	// Projects are further projects served by the same Scheduler.
	Projects []Project

	Forge     Forge
	Workspace Workspace
	Procs     recover.Procs

	Code   SessionStage
	Review SessionStage
	// Plan runs the planner sessions (hold=replan). Without it planner Runs
	// stay pending.
	Plan SessionStage
	// Rescue runs the rescuer sessions (hold=rescue, waiting(rescue), D-112).
	// Without it rescuer Runs stay pending until the rescue deadline.
	Rescue SessionStage
	// Intake runs the intake sessions (D-098); IntakeModel picks the model of
	// a turn from the draft's size (PI-3). Without Intake, or until
	// EnableIntake gives a reply channel, intake Runs are not started.
	Intake      SessionStage
	IntakeModel func(size model.Size) string
	Check       CheckStage
	Integrate   IntegrateStage
	Merge       MergeStage

	Constitution string
	BranchHead   func(ctx context.Context, reqID string) (string, error) // blueprint holds (D-223)
	Models       map[string]string                                       // role to model, for the runs of blueprint requirements (D-229)

	// Halted, if set, is asked before anything starts a model session or an
	// L0 run, for every project: true holds all of them back (D-110 1, the
	// global circuit breaker). Running sessions are not interrupted.
	Halted func() bool

	// Scarce, if set, says the model quota is scarce right now (D-210): for
	// a while after a usage limit only work of effective priority P0 and P1
	// takes a session; the rest waits. Nil means never scarce.
	Scarce func() bool

	// QueuedAlert is deadlines.queued_alert (D-153), also how long a planner or
	// rescuer Run may stay pending before alertStalled reports it (D-172); zero
	// means the default of one hour.
	QueuedAlert time.Duration

	// Watch configures the Run lifecycle (D-141): silence, API-error reruns,
	// failure reports and kept streams. The zero value switches it all off.
	Watch RunWatch

	// Spawn, if set, starts the background L0 run (D-202); the default is a goroutine.
	// Tests that need the run to end inside the Tick pass a function that calls f.
	Spawn func(f func())

	// Logf, if set, receives failures that do not stop a requirement (a
	// remote branch that could not be deleted after the merge, D-094).
	Logf func(format string, args ...any)

	// Usage, if set, receives the model usage of every ended Run for the
	// hourly resource history (D-120 1).
	Usage UsageRecorder

	// OnTransition, if set, sees every applied Transition (tests log RowIDs).
	OnTransition func(stepID string, ev state.Event, out state.Outcome)

	// Log, if set, receives one structured record per applied Transition and
	// per Run start and end, with project, req, step and run attributes
	// (D-108).
	Log *slog.Logger
}

// Scheduler drives steps through the state machine.
type Scheduler struct {
	d        Deps
	projects map[string]*Project // by name
	order    []string            // names in configuration order
	bp       Ticker              // blueprint executor (D-229)
	once     sync.Once           // index

	mu     sync.Mutex
	leases map[string]*gate.Lease // step id -> lease held while the step runs
	procs  map[string]Proc        // run id -> session started by this process
	checks map[string]*checkRun   // run id -> L0 run in flight in this process (checkrun.go); guarded by mu
	polls  map[string]*pollRec    // step id -> GitHub poll throttle (pollthrottle.go)

	stalledSeen map[string]time.Time  // requirement id -> first Tick that saw it stalled (stalled.go); guarded by mu
	silentRecs  map[string]*silentRec // run id -> what was seen of its stream (runwatch.go); guarded by mu

	dr *lifecycle.Drafts // the inbox and the owner's intake; built by index
	pl lifecycle.Planning

	obsMu  sync.Mutex
	obs    map[string]runAttrs // run id -> attributes of its log records (obs.go)
	causes map[string]string   // open wait causes by kind and step (waitcause.go)

	pass   map[string]int64 // project -> stride pass of the share picker (share.go); guarded by mu
	vtime  int64            // pass of the project served last: a project that was idle starts here, not behind
	floors map[string]int   // requirement id -> priority level inherited from the requirements waiting for it (order.go); guarded by mu
}

// New validates deps and returns a Scheduler.
func New(d Deps) (*Scheduler, error) {
	var missing []string
	for name, ok := range map[string]bool{
		"DB": d.DB != nil, "Engine": d.Engine != nil, "Clock": d.Clock != nil, "Gate": d.Gate != nil,
		"Meters": d.Meters != nil, "Home": d.Home != "", "Procs": d.Procs != nil,
	} {
		if !ok {
			missing = append(missing, name)
		}
	}
	list := d.projects()
	byName, pm, err := checkProjects(list)
	if err != nil {
		return nil, err
	}
	missing = append(missing, pm...)
	if len(missing) > 0 {
		return nil, fmt.Errorf("sched: missing dependencies: %s", strings.Join(sortedStrings(missing), ", "))
	}
	order := make([]string, len(list))
	for i, p := range list {
		order[i] = p.Name
	}
	return &Scheduler{d: d, projects: byName, order: order, leases: map[string]*gate.Lease{}, procs: map[string]Proc{}, bp: func(context.Context) (bool, error) { return false, nil }}, nil
}

// Tick does one scheduling round and reports whether any Transition was
// applied or any stage action ran.
func (s *Scheduler) Tick(ctx context.Context) (bool, error) {
	// FG-2: GitHub readings go stale after 10 minutes and the Gate then
	// answers "stale" to every non-P0 call; refresh them here (a no-op while
	// fresh). A failed probe is not fatal: the Gate decides from what it has.
	s.index()
	for _, n := range s.order {
		// Bounded (D-202): a probe that hangs must not hold the Tick, and with it
		// every requirement, for as long as the network does.
		fctx, cancel := clock.WithTimeout(ctx, s.d.Clock, freshLimit)
		_ = s.projects[n].Forge.EnsureFresh(fctx)
		cancel()
	}
	// The owner's inbox first (D-092), so a draft submitted now is scheduled
	// in this same round. A failing inbox does not hold the other phases back.
	// A failing phase does not hold the later ones back either.
	progressed, ierr := s.Drafts().Inbox(ctx)
	// After the inbox, so that the prerequisites a draft just named already
	// carry the priority of the requirement waiting for them (D-188).
	ferr := s.refreshFloors(ctx)
	errs := []error{ierr, ferr}
	for _, phase := range []func(context.Context) (bool, error){s.cleanup, s.plan, s.rescue, s.intake, s.derive, s.wake, s.reclaim, s.dispatch, s.reconcile, s.blueprint, s.reclaim} {
		p, err := phase(ctx)
		progressed = progressed || p
		errs = append(errs, err)
	}
	return progressed, errors.Join(errs...)
}

// cleanup is the reconciler rows for dropped requirements
// (lifecycle.CleanDropped) and for merged ones (lifecycle.CleanMerged, D-179).
// It never fails and is not held back by Halted: it only removes things.
func (s *Scheduler) cleanup(ctx context.Context) (bool, error) {
	cleanerOf := func(reqID string) lifecycle.Cleaner {
		if p := s.pj(reqID); p != nil && p.Cleanup != nil {
			return p.Cleanup
		}
		return nil
	}
	dropped := lifecycle.CleanDropped(ctx, s.d.DB, cleanerOf, s.logf)
	merged := lifecycle.CleanMerged(ctx, s.d.DB, cleanerOf, s.logf, mergedCleanPerPass)
	return dropped || merged, nil
}

func (s *Scheduler) logf(format string, args ...any) {
	if s.d.Logf != nil {
		s.d.Logf(format, args...)
	}
}

// apply calls state.Transition and reports it to the observer.
func (s *Scheduler) apply(ctx context.Context, stepID string, ev state.Event) (state.Outcome, error) {
	out, err := s.d.Engine.Transition(ctx, s.d.DB, stepID, ev)
	if err != nil {
		return out, fmt.Errorf("sched: transition %s on %s: %w", ev.Name, stepID, err)
	}
	s.logTransition(ctx, stepID, ev, out)
	if s.d.OnTransition != nil {
		s.d.OnTransition(stepID, ev, out)
	}
	return out, nil
}

// wake sends the exit events of waiting steps whose condition holds:
// deps_done (S10), fix_done / fix_dropped when the fix step of a waiting(fix)
// integrate step ended (S35, S36) and deadline_passed for the timed waits
// (quota, infra, access, rescue: S13, S14, S17, S25), queued steps (S09) and
// requirement holds (H12, H17, H18).
func (s *Scheduler) wake(ctx context.Context) (bool, error) {
	steps, err := s.stepsIn(ctx, "waiting")
	if err != nil {
		return false, err
	}
	// A step or requirement that cannot be read is reported, not fatal: the
	// other steps and the deadlines below still run (like dispatch).
	steps, orderErr := s.inOrder(ctx, steps) // the order of dispatch (D-189)
	errs := []error{orderErr}
	progressed := false
	now := s.d.Clock.Now()
	for _, st := range steps {
		did, err := s.wakeStep(ctx, st, now)
		progressed = progressed || did
		if err != nil {
			errs = append(errs, fmt.Errorf("sched: wake %s: %w", st.ID, err))
			if ctx.Err() != nil {
				return progressed, errors.Join(errs...) // the Tick is being cancelled
			}
		}
	}
	// The other deadlines of D-153: queued steps (S09) and requirement holds (H12, H17, H18).
	for _, f := range []func(context.Context) (bool, error){s.wakeQueued, s.wakeHolds} {
		p, err := f(ctx)
		progressed = progressed || p
		if err != nil {
			errs = append(errs, err)
			if ctx.Err() != nil {
				break
			}
		}
	}
	return progressed, errors.Join(errs...)
}

// wakeStep sends the exit event of one waiting step when its condition holds.
func (s *Scheduler) wakeStep(ctx context.Context, st stepRow, now time.Time) (bool, error) {
	name, err := s.wakeEvent(ctx, st, now)
	if err != nil || name == "" {
		return false, err
	}
	out, err := s.apply(ctx, st.ID, state.Event{Name: name})
	return err == nil && !out.Ignored, err
}

// wakeEvent is the exit event of one waiting step, or "" while its condition
// does not hold: deps_done (S10, also gated on prerequisite requirements,
// D-188), the fix outcome (S35, S36) or the timed events.
func (s *Scheduler) wakeEvent(ctx context.Context, st stepRow, now time.Time) (string, error) {
	switch st.Reason {
	case "deps":
		all, err := s.stepsOf(ctx, st.ReqID)
		if err != nil || !rw.DepsDone(st, all) {
			return "", err
		}
		ok, err := s.afterGate(ctx, st.ReqID)
		if err != nil || !ok {
			return "", err // a prerequisite requirement is not merged yet (D-188)
		}
		return "deps_done", nil
	case "fix":
		all, err := s.stepsOf(ctx, st.ReqID)
		if err != nil {
			return "", err
		}
		return fixOutcome(st, all), nil
	case "quota", "infra", "access", "rescue":
		return s.timedWakeEvent(ctx, st, now)
	}
	return "", nil // ci is handled by reconcile; the other reasons are out of M1 scope
}

// timedWakeEvent is the exit event of a timed waiting step (quota, infra, access, rescue):
// deadline_passed once the deadline is due, lease_granted (S12) for a quota
// wait whose lease the Gate would grant now, else "".
func (s *Scheduler) timedWakeEvent(ctx context.Context, st stepRow, now time.Time) (string, error) {
	if !st.Deadline.IsZero() && !now.Before(st.Deadline) {
		return "deadline_passed", nil
	}
	if st.Reason != "quota" {
		return "", nil
	}
	granted, err := s.leaseFree(ctx, st)
	if err != nil || !granted {
		return "", err
	}
	return "lease_granted", nil
}

// leaseFree reports whether the Gate would grant the lease a waiting(quota)
// step needs now (S12). S03 does not record why the Gate said wait, and the
// Gate's answer covers every reason (a busy slot as well as a model quota that
// has not reset), so asking it again is the one test that fits both. The probe
// lease is released at once: the step goes back to queued and dispatch takes
// its own, in priority order.
func (s *Scheduler) leaseFree(ctx context.Context, st stepRow) (bool, error) {
	req, err := s.loadReq(ctx, st.ReqID)
	if err != nil {
		return false, err
	}
	if st.Stage == "merge" && s.pollDue(st, pollQuota) {
		s.refreshBase(ctx, req, st)
		s.pollMark(st.ID, pollQuota, false)
	}
	dec, err := s.d.Gate.Acquire(ctx, s.demand(st, req))
	if err != nil {
		return false, err
	}
	s.release(dec.Lease)
	return dec.Allowed(), nil
}

// dispatch evaluates the guards of every queued step and sends the dispatch
// event. A lease is requested only when hold, budget and deps already allow
// the dispatch, and released again when the Transition does not start work
// that needs it (RC-2).
func (s *Scheduler) dispatch(ctx context.Context) (bool, error) {
	steps, err := s.stepsIn(ctx, "queued")
	if err != nil {
		return false, err
	}
	// One order for everything that wants a slot (D-189): queued steps and the
	// planner and rescuer Runs that have none yet.
	cands, err := s.candidates(ctx, steps)
	if err != nil && cands == nil {
		return false, err
	}
	progressed := false
	var errs []error // one candidate failing does not stop the ones after it
	if err != nil {
		errs = append(errs, err) // a step that could not be ordered; the others go on
	}
	pk := s.newPicker(cands) // D-211: across projects by share, within one by D-189
	for {
		c, ok := pk.next()
		if !ok {
			break
		}
		did, err := s.dispatchCand(ctx, c)
		progressed = progressed || did
		if err != nil {
			errs = append(errs, err)
			if ctx.Err() != nil {
				break
			}
		}
	}
	return progressed, errors.Join(errs...)
}

// dispatchStep sends the dispatch event of one queued step.
func (s *Scheduler) dispatchStep(ctx context.Context, st stepRow) (bool, error) {
	req, err := s.loadReq(ctx, st.ReqID)
	if err != nil {
		return false, err
	}
	if !s.codeOpen(req, st) {
		s.noteCause(req.ID, st.ID, "queue", s.queueCause(req, st))
		return false, nil // D-104: the project's base fails its own L0; the step stays queued
	}
	s.noteCause(req.ID, st.ID, "queue", "")
	all, err := s.stepsOf(ctx, st.ReqID)
	if err != nil {
		return false, err
	}
	over, ask, err := s.overBudget(ctx, req)
	if err != nil {
		return false, err
	}
	if over {
		if ask, err = s.withFailures(ctx, req, ask); err != nil {
			return false, err
		}
	}
	ev, lease, err := s.dispatchEvent(ctx, st, req, all, over)
	ev.Ask = ask
	if err != nil {
		return false, err
	}
	out, err := s.apply(ctx, st.ID, ev)
	if err != nil {
		s.release(lease)
		return false, err
	}
	progressed := !out.Ignored
	if lease != nil {
		if out.To.State == "running" {
			s.chargeShare(req.ID) // D-211: a step took a session slot
			if err := s.holdRun(ctx, st.ID, lease); err != nil {
				return progressed, err
			}
		} else {
			s.release(lease) // S07 starts waiting(ci): forge ops take their own leases
		}
	}
	return progressed, nil
}

// dispatchEvent builds the dispatch event for one queued step, acquiring a
// lease when hold, budget and deps already allow it.
func (s *Scheduler) dispatchEvent(ctx context.Context, st stepRow, req reqRow, all []stepRow, over bool) (state.Event, *gate.Lease, error) {
	ev := state.Event{Name: "dispatch", Deps: "pending", Budget: "ok"}
	if over {
		ev.Budget = "over"
	}
	if rw.DepsDone(st, all) {
		ev.Deps = "done"
		if ok, err := s.afterOpen(ctx, req); err != nil || !ok {
			ev.Deps = "pending" // a prerequisite requirement is not merged yet (D-188)
			if err != nil {
				return ev, nil, err
			}
		}
	}
	var lease *gate.Lease
	if req.Hold == state.HoldNone && !over && ev.Deps == "done" {
		if st.Stage == "merge" {
			s.refreshBase(ctx, req, st)
		}
		dec, err := s.d.Gate.Acquire(ctx, s.demand(st, req))
		if err != nil {
			return ev, nil, err
		}
		if dec.Allowed() {
			ev.Lease, lease = "ok", dec.Lease
		} else {
			ev.Lease, ev.ResetsAt = "wait", dec.Wait.Until
			s.noteCause(req.ID, st.ID, "queue", "lease "+dec.Wait.Reason)
		}
	}
	return ev, lease, nil
}

// codeOpen is false for a code step of a project whose health gate is closed,
// and, while the global breaker is open (D-110 1), for every step that would
// start a session or L0.
func (s *Scheduler) codeOpen(req reqRow, st stepRow) bool {
	if !s.opens(req.ID) { // D-127: a project failing its onboarding privacy items is not served
		return false
	}
	if st.Type != "integrate" && s.halted() && (st.Stage == "code" || st.Stage == "review" || st.Stage == "check") {
		return false
	}
	p := s.pj(req.ID)
	return st.Stage != "code" || p == nil || p.CodeOpen == nil || p.CodeOpen()
}

func (s *Scheduler) halted() bool { return s.d.Halted != nil && s.d.Halted() }

// Idle reports whether no Run (session or L0) is pending or running.
func (s *Scheduler) Idle(ctx context.Context) (bool, error) {
	var n int
	err := s.d.DB.Read(ctx, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM runs WHERE status IN ('pending', 'running')`).Scan(&n)
	})
	return n == 0, err
}

// refreshBase polls the repository once so that the base-health reading the
// merge lease depends on is fresh. RES-BASE is not passive: a missing or
// stale reading makes the Gate answer "unmeasured" to every non-P0 merge, and
// the daemon's periodic batch poll (FG-7) does not exist yet. A failed poll
// is not fatal: the Gate then decides from what it has.
func (s *Scheduler) refreshBase(ctx context.Context, req reqRow, st stepRow) {
	if p := s.pj(req.ID); p != nil {
		p.Forge.RefreshBase(ctx, s.opsCall(req, st))
	}
}

func (s *Scheduler) hold(stepID string, l *gate.Lease) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.leases[stepID] = l
}

// takeLease removes and returns the lease held for a step.
func (s *Scheduler) takeLease(stepID string) *gate.Lease {
	s.mu.Lock()
	defer s.mu.Unlock()
	l := s.leases[stepID]
	delete(s.leases, stepID)
	return l
}

func (s *Scheduler) peekLease(stepID string) *gate.Lease {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.leases[stepID]
}

func (s *Scheduler) release(l *gate.Lease) {
	if l != nil {
		_ = l.Release()
	}
}

// settle closes a lease whose Run ended; slots are not consumed amounts, so
// nothing is reported as actual use (the reservation goes back in full).
func (s *Scheduler) settle(ctx context.Context, l *gate.Lease) error {
	if l == nil {
		return nil
	}
	if _, err := l.Settle(ctx, nil); err != nil && !errors.Is(err, gate.ErrClosed) {
		return err
	}
	return nil
}

func sortedStrings(in []string) []string {
	out := append([]string{}, in...)
	sort.Strings(out)
	return out
}

// mergedCleanPerPass bounds the session repositories deleted per reconciler
// pass for merged requirements (D-179): the first pass after a deployment may
// find dozens of ~4,000-file directories; the rest follow on the next passes.
const mergedCleanPerPass = 8
