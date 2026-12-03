package sched

// The world of the random state-machine test (test:state-machine-random-sequences).
// It is the real Scheduler, Engine and sqlite stores on a fake clock; only what
// lies behind the sched ports is scripted: model sessions (a process table),
// the L0 check, the integrate stage (push, pull request, L1), the merge stage
// and the forge. The e2e kit is not used: it runs real processes and git, and
// a property test needs hundreds of sequences of dozens of steps.

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/pipeline/lifecycle"
	"github.com/andrewrong/foreman/internal/pipeline/recover"
	"github.com/andrewrong/foreman/internal/pipeline/state"
	"github.com/andrewrong/foreman/internal/resource/gate"
	"github.com/andrewrong/foreman/internal/resource/ledger"
	"github.com/andrewrong/foreman/internal/resource/meter"
	"github.com/andrewrong/foreman/internal/spec/model"
	"github.com/andrewrong/foreman/internal/store/sqlite"
)

const (
	smSessionTimeout = 30 * time.Minute
	smRepo           = "o/r"
	smMergeSlot      = "local/slots/merge/" + smRepo
)

// smShot is one scripted result of a non-session stage call. A nil ev with a
// nil err means "nothing to report yet"; cause labels what the world says the
// outcome is made of, for invariant 5.
type smShot struct {
	ev     *model.Event
	err    error
	cause  string
	pushed bool // integrate: the stage pushed (a refused push the fast-forward settled)
	label  string
}

type smProc struct {
	pf    recover.PidFile
	alive bool
}

// smApplied is one Transition the scheduler applied, as OnTransition saw it.
type smApplied struct {
	step string
	ev   state.Event
	out  state.Outcome
}

type smWorld struct {
	logf   func(string, ...any)
	home   string
	clk    *clock.Fake
	stores *sqlite.Stores
	meters *meter.Store
	s      *Scheduler

	// Everything below is the world outside the daemon: it survives a restart.
	procs      map[string]*smProc // run dir -> session process
	finish     map[string]model.Event
	collectErr map[string]error
	script     map[string][]smShot // "check", "integrate", "merge"
	integCalls map[string]int
	nextPid    int
	nextReq    int
	slots      int64 // session slots; 0 means two
	drainUntil time.Time

	limitDirs map[string]bool // run dirs whose ended session left the usage-limit result (the world's QuotaEnd)
	limitHits int

	launches, l0Runs, integrateRuns, mergeRuns int
	applied                                    []smApplied
	reqApplied                                 int // TransitionReq calls the test itself made
	problems                                   []string
}

func newSMWorld(logf func(string, ...any)) (*smWorld, error) {
	root, err := os.MkdirTemp("", "smw")
	if err != nil {
		return nil, err
	}
	w := &smWorld{logf: logf, home: filepath.Join(root, "h"), clk: clock.NewFake(time.Unix(1_800_000_000, 0)),
		procs: map[string]*smProc{}, finish: map[string]model.Event{}, collectErr: map[string]error{},
		script: map[string][]smShot{}, integCalls: map[string]int{}, nextPid: 4000, limitDirs: map[string]bool{}}
	if err := os.MkdirAll(w.home, 0o700); err != nil {
		return nil, err
	}
	return w, w.boot()
}

// TestMain migrates the databases once; every test world copies them.
func TestMain(m *testing.M) { os.Exit(sqlite.WithTemplate(m.Run)) }

func (w *smWorld) dbDir() string { return filepath.Join(filepath.Dir(w.home), "db") }

// boot opens the stores and builds a Scheduler over them, as a (re)started
// daemon does: recover.Startup rebuilds the ledger and the leases are adopted.
func (w *smWorld) boot() error {
	ctx := context.Background()
	stores, err := sqlite.OpenTemplated(ctx, w.dbDir(), w.clk)
	if err != nil {
		return err
	}
	w.stores = stores
	w.meters = meter.NewStore()
	mc := meter.DefaultConfig()
	mc.SessionSlots = 2
	if w.slots > 0 {
		mc.SessionSlots = w.slots
	}
	led := ledger.New()
	g := gate.New(gate.Options{Clock: w.clk, Config: mc, Meters: w.meters, Ledger: led})
	proj := Project{Name: "a", Slots: Slots{REST: "github/rest", Write: "github/content-create", Merge: smMergeSlot},
		Forge: smForge{w}, Workspace: &recWorkspace{}, Code: &smSession{w: w, role: RoleCoder}, Review: &smSession{w: w, role: RoleReviewer},
		Plan: &smSession{w: w, role: RolePlanner}, Rescue: &smSession{w: w, role: RoleRescuer},
		Check: smCheck{w}, Integrate: smIntegrate{w}, Merge: smMerge{w}}
	s, err := New(Deps{DB: stores.Work, Engine: state.NewEngine(w.clk, state.Config{}), Clock: w.clk, Gate: g, Meters: w.meters,
		Home: w.home, Procs: smProcs{w}, Projects: []Project{proj}, Halted: w.halted, Watch: w.watch(), Spawn: func(f func()) { f() },
		OnTransition: func(id string, ev state.Event, out state.Outcome) {
			w.applied = append(w.applied, smApplied{id, ev, out})
		}})
	if err != nil {
		return err
	}
	rep, err := recover.Startup(ctx, recover.Deps{Stores: stores, Gate: g, Ledger: led, Project: "a", Home: w.home, Procs: smProcs{w}})
	if err != nil {
		return err
	}
	s.AdoptLeases(rep.Leases)
	w.s = s
	return nil
}

// restart is a daemon restart: stores closed and reopened, every in-memory
// thing of the scheduler gone; session processes keep running.
func (w *smWorld) restart() error {
	if err := w.stores.Close(); err != nil {
		return err
	}
	return w.boot()
}

func (w *smWorld) close() {
	_ = w.stores.Close()
	_ = os.RemoveAll(filepath.Dir(w.home))
}

func (w *smWorld) halted() bool { return !w.drainUntil.IsZero() && w.clk.Now().Before(w.drainUntil) }

func (w *smWorld) problem(format string, args ...any) {
	w.problems = append(w.problems, fmt.Sprintf(format, args...))
}

// submit puts a valid size-s draft into the owner's inbox.
func (w *smWorld) submit() (string, error) {
	w.nextReq++
	id := fmt.Sprintf("R-a-%d", w.nextReq)
	raw, err := json.Marshal(inboxDraft(id, "s"))
	if err != nil {
		return "", err
	}
	dir := lifecycle.InboxDir(w.home)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	return id, os.WriteFile(filepath.Join(dir, id+".json"), raw, 0o600)
}

func (w *smWorld) push(stage string, shot smShot) { w.script[stage] = append(w.script[stage], shot) }

func (w *smWorld) shot(stage string) (smShot, bool) {
	q := w.script[stage]
	if len(q) == 0 {
		return smShot{}, false
	}
	w.script[stage] = q[1:]
	return q[0], true
}

// liveDirs lists the run dirs of live session processes, sorted so that a drawn
// index means the same thing on every replay.
func (w *smWorld) liveDirs() []string {
	var out []string
	for dir, p := range w.procs {
		if p.alive {
			out = append(out, dir)
		}
	}
	sort.Strings(out)
	return out
}

// smProcs is the process table behind recover.Procs.
type smProcs struct{ w *smWorld }

func (p smProcs) ReadPid(dir string) (recover.PidFile, bool, error) {
	if pr, ok := p.w.procs[dir]; ok {
		return pr.pf, true, nil
	}
	return recover.PidFile{}, false, nil
}

func (p smProcs) Alive(pf recover.PidFile) bool {
	for _, pr := range p.w.procs {
		if pr.pf == pf {
			return pr.alive
		}
	}
	return false
}

func (p smProcs) ForgetPid(dir string) error { delete(p.w.procs, dir); return nil }

func (p smProcs) KillRun(dir string) ([]int, error) {
	if pr, ok := p.w.procs[dir]; ok && pr.alive {
		pr.alive = false
		return []int{pr.pf.Pid}, nil
	}
	return nil, nil
}

// smSession is a model session stage (coder or reviewer). Start forks a
// process into the table; what the session leaves is chosen when the process
// ends (finish) and read back by Collect.
type smSession struct {
	w    *smWorld
	role string
}

func (smSession) Timeout() time.Duration { return smSessionTimeout }

func (c *smSession) Start(_ context.Context, job SessionJob, lock func() error) (Proc, error) {
	if err := lock(); err != nil {
		return nil, err
	}
	if c.w.halted() {
		c.w.problem("a %s session of %s was started while the daemon drains", job.Role, job.StepID)
	}
	c.w.launches++
	c.w.nextPid++
	c.w.procs[job.RunDir] = &smProc{pf: recover.PidFile{Pid: c.w.nextPid, StartTime: "t" + job.RunID}, alive: true}
	return nil, nil
}

func (c *smSession) Collect(_ context.Context, job SessionJob, _ Proc, timedOut bool) (model.Event, error) {
	failed := map[string]string{RolePlanner: model.EventPlannerFailed, RoleRescuer: model.EventRescueFailed}[c.role]
	if timedOut {
		if failed != "" {
			return model.Event{Name: failed, Detail: "session timed out"}, nil
		}
		return model.Event{Name: model.EventInfra, Detail: "session timed out"}, nil
	}
	if err := c.w.collectErr[job.RunID]; err != nil {
		return model.Event{}, err
	}
	if ev, ok := c.w.finish[job.RunID]; ok {
		if ev.Decision == "drop" { // a rescuer may drop a step; dropping a requirement is the owner's call (D-134 2)
			if job.StepID == "" {
				return model.Event{Name: model.EventRescueFailed, Detail: "decision drop_requirement is not allowed"}, nil
			}
			ev.Decision = "drop_step"
		}
		return ev, nil
	}
	// A process that ended on its own (a restart lost the handle) left nothing.
	if failed != "" {
		return model.Event{Name: failed, Detail: "session ended without a result"}, nil
	}
	return model.Event{Name: model.EventInfra, Detail: "session ended without result.json"}, nil
}

type smForge struct{ w *smWorld }

func (f smForge) EnsureFresh(context.Context) error {
	f.w.meters.IngestGitHub("github/rest", meter.GitHubLimits{Limit: 5000, Remaining: 4900, ResetUnix: f.w.clk.Now().Add(time.Hour).Unix()}, f.w.clk.Now())
	return nil
}

func (f smForge) RefreshBase(context.Context, Call) {
	f.w.meters.IngestBaseHealth(smRepo, true, f.w.clk.Now())
}

type smCheck struct{ w *smWorld }

func (c smCheck) Run(_ context.Context, job CheckJob) (model.Event, error) {
	if c.w.halted() {
		c.w.problem("an L0 check of %s ran while the daemon drains", job.StepID)
	}
	c.w.l0Runs++
	if sh, ok := c.w.shot("check"); ok {
		if sh.err != nil {
			return model.Event{}, sh.err
		}
		return *sh.ev, nil
	}
	return model.Event{Name: model.EventCheckPass, Head: "h-" + job.RunID}, nil
}

type smIntegrate struct{ w *smWorld }

// Run follows the real stage: the first call pushes and opens the pull request,
// later calls read L1. Events that exist only at the deadline (ci_progress,
// lease_wait, deadline_passed) are held back until the step's deadline passed.
func (i smIntegrate) Run(_ context.Context, job IntegrateJob) (IntegrateResult, error) {
	w := i.w
	if w.halted() {
		w.problem("the integrate stage of %s ran while the daemon drains", job.ReqID)
	}
	w.integrateRuns++
	first := w.integCalls[job.ReqID] == 0
	w.integCalls[job.ReqID]++
	res := IntegrateResult{PR: 7, Head: "pr-head-" + job.ReqID, Polled: true}
	if first {
		res.Pushed = true
	}
	if q := w.script["integrate"]; len(q) > 0 {
		if atDeadline(q[0].ev) && !job.DeadlinePassed {
			return res, nil
		}
		one, _ := w.shot("integrate")
		if one.err != nil {
			return IntegrateResult{}, one.err
		}
		res.Pushed = res.Pushed || one.pushed
		res.Event = one.ev
		return res, nil
	}
	if !first {
		res.Event = &model.Event{Name: model.EventL1Pass, PR: 7, Head: res.Head}
	}
	return res, nil
}

func atDeadline(ev *model.Event) bool {
	return ev != nil && (ev.Name == model.EventCIProgress || ev.Name == model.EventLeaseWait || ev.Name == model.EventDeadlinePassed)
}

type smMerge struct{ w *smWorld }

func (m smMerge) Run(_ context.Context, job MergeJob) (MergeResult, error) {
	w := m.w
	if w.halted() {
		w.problem("the merge stage of %s ran while the daemon drains", job.ReqID)
	}
	w.mergeRuns++
	if q := w.script["merge"]; len(q) > 0 {
		if atDeadline(q[0].ev) && !job.DeadlinePassed {
			return MergeResult{Head: job.Head}, nil
		}
		one, _ := w.shot("merge")
		if one.err != nil {
			return MergeResult{}, one.err
		}
		return MergeResult{Head: job.Head, Event: one.ev}, nil
	}
	return MergeResult{Head: job.Head, Event: &model.Event{Name: model.EventMerged, PR: job.PR}}, nil
}

// causeMark tags an injected event so that invariant 5 can tell what the world
// meant it to be, whatever the state machine did with the text.
func causeMark(cause string) string { return "[cause=" + cause + "]" }

func causeOf(texts ...string) string {
	for _, t := range texts {
		if _, rest, ok := strings.Cut(t, "[cause="); ok {
			c, _, _ := strings.Cut(rest, "]")
			return c
		}
	}
	return ""
}

// watch is the Run lifecycle seam of the usage limit: a session whose dir is in
// limitDirs ended on it; a hit pauses dispatch for an hour, as the breaker does.
func (w *smWorld) watch() RunWatch {
	return RunWatch{
		QuotaEnd: func(dir string, _ time.Time) (time.Time, bool) { return time.Time{}, w.limitDirs[dir] },
		QuotaHit: func(_ context.Context, _ time.Time) {
			w.limitHits++
			w.drainUntil = w.clk.Now().Add(time.Hour)
		},
	}
}
