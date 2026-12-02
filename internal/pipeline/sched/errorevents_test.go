package sched

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/pipeline/state"
	"github.com/andrewrong/foreman/internal/resource/meter"
	"github.com/andrewrong/foreman/internal/spec/model"
)

// errIntegrate and errMerge fail every call with err.
type errIntegrate struct{ err error }

func (e errIntegrate) Run(context.Context, IntegrateJob) (IntegrateResult, error) {
	return IntegrateResult{}, e.err
}

type errWorkspace struct {
	recWorkspace
	err error
}

func (w *errWorkspace) CreateSessionRepo(context.Context, string, string) (string, error) {
	return "", w.err
}

// errCase is one stage handler that fails, in the configuration it runs in.
type errCase struct {
	name                      string
	typ, state, stage, reason string
	role                      string
	project                   func(tp testProject, err error) Project
	// wantFirst is where a plain (transient) error leaves the step after one Tick.
	wantFirst string
	// meters, when set, is the Gate's meter store (a merge step needs readings to get its lease).
	meters *meter.Store
}

func errCases() []errCase {
	return []errCase{
		{name: "check", typ: "build", state: "running", stage: "check", role: "check", wantFirst: "running/",
			project: func(tp testProject, err error) Project {
				p := tp.project("a")
				p.Check = &erringCheck{errs: []error{err}}
				return p
			}},
		{name: "integrate", typ: "integrate", state: "waiting", stage: "check", reason: "ci", role: "ci_watch", wantFirst: "waiting/ci",
			project: func(tp testProject, err error) Project {
				p := tp.project("a")
				p.Integrate = errIntegrate{err}
				return p
			}},
		{name: "code", typ: "build", state: "running", stage: "code", role: "coder", wantFirst: "running/",
			project: func(tp testProject, err error) Project {
				p := tp.project("a")
				p.Workspace = &errWorkspace{err: err}
				return p
			}},
	}
}

// errEnv is a scheduler with one step in the configuration of c and a Run for it.
func errEnv(t *testing.T, c errCase, err error) *Scheduler {
	t.Helper()
	if c.meters == nil {
		c.meters = meter.NewStore()
	}
	s, _ := multiEnvMeters(t, c.meters, c.project(newTestProject(), err))
	ctx := context.Background()
	req := model.Requirement{ID: "R-a-1", Kind: "feature", Source: "owner", Priority: "P2", SpecVersion: 1, Branch: "b", Size: "s", Status: "submitted"}
	if err := state.InsertRequirement(ctx, s.d.DB, req); err != nil {
		t.Fatal(err)
	}
	step := model.Step{ID: "R-a-1/S1", ReqID: "R-a-1", Type: model.StepType(c.typ), Goal: "g", State: model.StepState(c.state),
		Stage: model.Stage(c.stage), Reason: c.reason}
	if err := state.InsertStep(ctx, s.d.DB, s.d.Clock, step); err != nil {
		t.Fatal(err)
	}
	execSQL(t, s, `INSERT INTO pull_requests (req_id, number, head_branch, head_sha, state) VALUES ('R-a-1', 7, 'b', 'h', 'open')`)
	execSQL(t, s, `INSERT INTO runs (id, req_id, step_id, role, status, spec_version, dir, config_rev, started_at)
		VALUES ('rc1', 'R-a-1', 'R-a-1/S1', '`+c.role+`', 'pending', 1, 'd', 1, '2026-11-28T09:57:00.000000000Z')`)
	return s
}

func runningRuns(t *testing.T, s *Scheduler) int {
	t.Helper()
	var n int
	if err := s.d.DB.Read(context.Background(), func(tx *sql.Tx) error {
		return tx.QueryRow(`SELECT COUNT(*) FROM runs WHERE status = 'running'`).Scan(&n)
	}); err != nil {
		t.Fatal(err)
	}
	return n
}

// test:handler-error-becomes-event (D-151): for every stage handler, an error
// is turned into an event by the one choke point. A transient error is counted
// on the step and, the second time, puts it on the infra backoff with its Run
// ended; an error that needs a person holds the requirement at once. Nothing is
// left running.
func TestHandlerErrorBecomesEvent(t *testing.T) {
	for _, c := range errCases() {
		t.Run(c.name+"/transient", func(t *testing.T) { transientCase(t, c) })
		t.Run(c.name+"/needs action", func(t *testing.T) { needsActionCase(t, c) })
	}
}

func transientCase(t *testing.T, c errCase) {
	ctx := context.Background()
	s := errEnv(t, c, errors.New("dial tcp: connection reset"))
	if _, err := s.Tick(ctx); err == nil {
		t.Fatal("the first error was not reported")
	}
	st, reason := stepRowOf(t, s, "R-a-1/S1")
	if got := st + "/" + reason; got != c.wantFirst {
		t.Fatalf("after the first error the step is %s, want %s", got, c.wantFirst)
	}
	if n := tickErrorsOf(t, s); n != 1 {
		t.Fatalf("tick_errors = %d after one error, want 1 (persisted)", n)
	}
	if _, err := s.Tick(ctx); err != nil {
		t.Fatalf("the second identical error was still raised: %v", err)
	}
	if st, reason := stepRowOf(t, s, "R-a-1/S1"); st != "waiting" || reason != "infra" {
		t.Fatalf("after the second identical error the step is %s/%s, want waiting/infra", st, reason)
	}
	if n := runningRuns(t, s); n != 0 {
		t.Fatalf("%d Runs still running", n)
	}
}

func needsActionCase(t *testing.T, c errCase) {
	ctx := context.Background()
	s := errEnv(t, c, model.NeedsAction("请安装 python 工具链", errors.New("toolchain missing")))
	if _, err := s.Tick(ctx); err != nil {
		t.Fatalf("a needs-action error is an event, not a Tick error: %v", err)
	}
	if st, reason := stepRowOf(t, s, "R-a-1/S1"); st != "waiting" || reason != "hold" {
		t.Fatalf("step is %s/%s, want waiting/hold", st, reason)
	}
	var what string
	if err := s.d.DB.Read(ctx, func(tx *sql.Tx) error {
		return tx.QueryRow(`SELECT what FROM asks WHERE req_id = 'R-a-1' AND status = 'open'`).Scan(&what)
	}); err != nil || !strings.Contains(what, "请安装 python 工具链") || !strings.Contains(what, "R-a-1/S1") {
		t.Fatalf("ask = %q, %v: want the Chinese reason naming the step", what, err)
	}
	if n := runningRuns(t, s); n != 0 {
		t.Fatalf("%d Runs still running", n)
	}
}

func tickErrorsOf(t *testing.T, s *Scheduler) int {
	t.Helper()
	st, err := s.loadStep(context.Background(), "R-a-1/S1")
	if err != nil {
		t.Fatal(err)
	}
	return st.TickErrors
}

// test:planner-prestep-error-is-planner-failed (D-151): an error before the
// planner session starts (here: no session repo can be made) ends the Run with
// planner_failed, which table B counts (H04), instead of failing every Tick.
func TestPlannerPrestepErrorIsPlannerFailed(t *testing.T) {
	ctx := context.Background()
	p := newTestProject().project("a")
	p.Workspace = &errWorkspace{err: errors.New("clone: no space left on device")}
	p.Plan = &countingStage{}
	s, home := multiEnv(t, p)
	putInbox(t, home, "a.json", inboxDraft("R-a-1", "m"))
	if handled, err := s.Drafts().Inbox(ctx); err != nil || !handled {
		t.Fatalf("inbox = %v, %v", handled, err)
	}
	// D-220: the submit leaves one step; drop it and replan, as a failed step's
	// replan choice does, to get the planner Run this test is about.
	if err := s.d.DB.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.Exec(`DELETE FROM steps WHERE req_id = 'R-a-1'`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.d.Engine.TransitionReq(ctx, s.d.DB, "R-a-1", state.Event{Name: "replan_trigger", Detail: "test"}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Tick(ctx); err != nil {
		t.Fatalf("the pre-step error was raised instead of becoming an event: %v", err)
	}
	var ended, failures int
	if err := s.d.DB.Read(ctx, func(tx *sql.Tx) error {
		if err := tx.QueryRow(`SELECT COUNT(*) FROM runs WHERE role = 'planner' AND status = 'ended'`).Scan(&ended); err != nil {
			return err
		}
		return tx.QueryRow(`SELECT COALESCE(json_extract(req_counters, '$.planner_failures'), 0) FROM requirements WHERE id = 'R-a-1'`).Scan(&failures)
	}); err != nil {
		t.Fatal(err)
	}
	if ended != 1 || failures != 1 {
		t.Fatalf("%d planner Runs ended, planner_failures = %d: want 1 and 1", ended, failures)
	}
}

// blockingCheck holds the L0 run until its context ends.
type blockingCheck struct{ started chan struct{} }

func (b blockingCheck) Run(ctx context.Context, _ CheckJob) (model.Event, error) {
	close(b.started)
	<-ctx.Done()
	return model.Event{}, ctx.Err()
}

// test:hung-handler-times-out (D-151): a handler that never returns cannot
// freeze the Tick; it is cancelled after its limit on the injected clock and the
// timeout is a counted handler error.
func TestHungHandlerTimesOut(t *testing.T) {
	b := blockingCheck{started: make(chan struct{})}
	c := errCases()[0]
	s := errEnv(t, c, nil)
	s.projects["a"].Check = b
	done := make(chan error, 1)
	go func() { _, err := s.Tick(context.Background()); done <- err }()
	<-b.started
	s.d.Clock.(*clock.Fake).Advance(checkTimeout)
	err := <-done
	if err == nil || !strings.Contains(err.Error(), "handler timed out after 1h0m0s") {
		t.Fatalf("Tick error = %v, want the timeout", err)
	}
	if n := tickErrorsOf(t, s); n != 1 {
		t.Fatalf("tick_errors = %d, want the timeout counted once", n)
	}
}

// intStage counts how often the integrate handler is called.
type intStage struct{ calls *int }

func (i intStage) Run(context.Context, IntegrateJob) (IntegrateResult, error) {
	*i.calls++
	return IntegrateResult{}, nil
}

// test:drain-releases-pidless-run (D-148, D-151): a Run of foremand's own with no
// process (ci_watch) that is recorded running while the daemon drains goes back
// to pending, so the drain does not wait for it, and its handler is not called.
func TestDrainReleasesPidlessRun(t *testing.T) {
	calls := 0
	c := errCases()[1]
	c.project = func(tp testProject, _ error) Project {
		p := tp.project("a")
		p.Integrate = intStage{&calls}
		return p
	}
	s := errEnv(t, c, nil)
	execSQL(t, s, `UPDATE runs SET status = 'running' WHERE id = 'rc1'`)
	s.d.Halted = func() bool { return true }
	if _, err := s.Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	if n := runningRuns(t, s); n != 0 {
		t.Fatalf("%d Runs still running while draining", n)
	}
	if calls != 0 {
		t.Fatalf("the ci_watch handler ran %d times while draining", calls)
	}
}
