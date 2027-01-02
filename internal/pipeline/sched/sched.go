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
	"github.com/andrewrong/foreman/internal/pipeline/sched/rows"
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
	// Poll sets the GitHub poll intervals of a waiting step (D-362); zero keeps D-119's.
	Poll PollConfig
	// TmpRoot is the directory of the per-Run short TMPDIRs (D-102); empty
	// leaves them alone.
	TmpRoot string
	// GoCacheMaxBytes caps the Go build cache under TmpRoot (D-580); zero is the
	// production default, 6 GiB.
	GoCacheMaxBytes int64
	// TmpFree overrides the reading of TmpRoot's own volume (D-629); tests only.
	TmpFree func() (int, bool)
	// WindowTmpApply lets the cleaning inside the windows' TMPDIRs delete; off,
	// it only records what would go (D-736).
	WindowTmpApply bool
	// TmpChanged overrides a file's change time in that cleaning, TmpOpen its
	// listing of open files; tests only.
	TmpChanged func(path string) time.Time
	TmpOpen    func() (map[uint64]bool, error)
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
	Accepting    func(project string) (bool, string)                     // intake gate (D-323); nil = always open
	Files        func(raw []byte, keep bool) []string                    // files of a draft (D-526); nil = none kept
	RemoteHead   func(ctx context.Context, reqID string) (string, error) // the same branch as the remote sees it (D-318)
	Models       map[string]string                                       // role to model, for the runs of blueprint requirements (D-229)

	// Halted, if set, is asked before anything starts a model session or an
	// L0 run, for every project: true holds all of them back (D-110 1, the
	// global circuit breaker). Running sessions are not interrupted.
	Halted func() bool

	// Breaker, if set, is true while the global circuit breaker alone is open
	// (D-110 1), a subset of Halted. A drain holds only what has not started;
	// the breaker also leaves a finished L0 run uncollected (D-533).
	Breaker func() bool

	// QuotaPausedUntil, if set, is when the running usage-limit pause ends,
	// the zero time when none runs (D-173, D-729).
	QuotaPausedUntil func() time.Time

	// Scarce, if set, says the model quota is scarce right now (D-210): for
	// a while after a usage limit only work of effective priority P0 and P1
	// takes a session; the rest waits. Nil means never scarce.
	Scarce func() bool

	// QueuedAlert is deadlines.queued_alert (D-153), also the age of a queued
	// requirement that is reported as stuck; zero means the default of one hour.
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

	mu      sync.Mutex
	leases  map[string]*gate.Lease // step id -> lease held while the step runs
	tried   map[string]int         // requirement id -> rows.CleanUp's memory of its sweep (D-670)
	procs   map[string]Proc        // run id -> session started by this process
	watched map[string]bool        // run id -> adopted session with its watchdog back
	checks  map[string]*checkRun   // run id -> L0 run in flight in this process (checkrun.go); guarded by mu
	polls   map[string]*pollRec    // step id -> GitHub poll throttle (pollthrottle.go)

	based   map[string]bool // run id -> the default branch was brought into the session repo for it (syncbase.go); guarded by mu
	adopted map[string]bool // run id -> the remote branch was adopted for it (adoptremote.go); guarded by mu

	goCacheSkipSince time.Time // since when every trim found the Go cache in use (zero: not skipping); guarded by mu
	tmpSwept         time.Time // when the tmp root was last swept (tmpsweep.go); guarded by mu

	silentRecs    map[string]*silentRec   // run id -> what was seen of its stream (runwatch.go); guarded by mu
	deliveredRecs map[string]deliveredRec // run id -> its delivered result (runwatch.go); guarded by mu

	quotaSeen map[string]int64 // stdout.log size when its quota windows were last read (D-515)

	dr *lifecycle.Drafts // the inbox and the owner's intake; built by index

	obsMu     sync.Mutex
	obs       map[string]runAttrs // run id -> attributes of its log records (obs.go)
	causes    map[string]string   // open wait causes by kind and step (waitcause.go)
	gateWait  map[string]string   // step id -> latest Gate wait reason (gatewait.go)
	gateNoted map[string]string   // run id -> the Gate reason written on it (gatewait.go)

	floors map[string]int // requirement id -> priority level inherited from the requirements waiting for it (order.go); guarded by mu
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
	return &Scheduler{d: d, projects: byName, order: order, leases: map[string]*gate.Lease{}, tried: map[string]int{}, procs: map[string]Proc{}, bp: func(context.Context) (bool, error) { return false, nil }}, nil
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
	for _, phase := range []func(context.Context) (bool, error){s.cleanup, s.sweepTmp, s.intake, s.reclaim, s.blueprint, s.reclaim} {
		p, err := phase(ctx)
		progressed = progressed || p
		errs = append(errs, err)
	}
	return progressed, errors.Join(errs...)
}

// cleanup is the reconciler rows for dropped requirements
// (bpapply.CleanDropped) and for merged ones (bpapply.CleanMerged, D-179), run
// by rows.CleanUp.
// It never fails and is not held back by Halted: it only removes things.
func (s *Scheduler) cleanup(ctx context.Context) (bool, error) {
	return rows.CleanUp(ctx, s.d.DB, s.pj, s.logf, s.tried, mergedCleanPerPass), nil
}

func (s *Scheduler) logf(format string, args ...any) {
	if s.d.Logf != nil {
		s.d.Logf(format, args...)
	}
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

// IdleFor reports whether the project has no Run (session, L0 or ci_watch)
// pending or running; other projects' Runs do not count (D-552).
func (s *Scheduler) IdleFor(ctx context.Context, project string) (bool, error) {
	var reqs []string
	err := s.d.DB.Read(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `SELECT DISTINCT req_id FROM runs WHERE status IN ('pending', 'running')`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var id string
			if err := rows.Scan(&id); err != nil {
				return err
			}
			reqs = append(reqs, id)
		}
		return rows.Err()
	})
	if err != nil {
		return false, err
	}
	for _, id := range reqs {
		if s.nameOf(id) == project {
			return false, nil
		}
	}
	return true, nil
}

// refreshBase polls the repository once so that the base-health reading the
// merge lease depends on is fresh. RES-BASE is not passive: a missing or
// stale reading makes the Gate answer "unmeasured" to every non-P0 merge; the
// periodic default branch poll (D-371) is minutes apart and a quota wait can
// stop it. A failed poll is not fatal: the Gate then decides from what it has.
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
// pass for merged requirements (D-179), and the finished ones swept (D-670): the first pass after a deployment may
// find dozens of ~4,000-file directories; the rest follow on the next passes.
const mergedCleanPerPass = 8

// saveReserved persists the items of a Run's lease in runs.reserved, from which
// a restarted foremand rebuilds the ledger (RT-5).
func (s *Scheduler) saveReserved(ctx context.Context, runID string, l *gate.Lease) error {
	return s.d.DB.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `UPDATE runs SET reserved = ? WHERE id = ?`, recover.ReservedJSON(l.Items()), runID)
		return err
	})
}
