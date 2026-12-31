// Package bpexec drives requirements on the blueprint flow (D-229): each Tick
// it looks at every live blueprint requirement and does what its state asks
// (queue, lease, run the stage, apply the stage's event). All state lives in
// requirements.bp (through bpapply.Blueprint and fx) and the runs table, so
// a restarted foreman finds the same work. The stage handlers themselves are
// the scheduler's; Host is the seam.
package bpexec

import (
	"cmp"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/pipeline/bpapply"
	"github.com/andrewrong/foreman/internal/pipeline/sched/rows"
	"github.com/andrewrong/foreman/internal/pipeline/state/blueprint"
	"github.com/andrewrong/foreman/internal/pipeline/state/blueprint/fx"
	"github.com/andrewrong/foreman/internal/pipeline/state/decide"
	"github.com/andrewrong/foreman/internal/spec/model"
	"github.com/andrewrong/foreman/internal/store/sqlite"
)

// Host is what the scheduler lends: the project check, the dispatch lease, the
// stage handlers of a state and the model a role runs with.
type Host interface {
	Serves(reqID string) bool
	// Acquire asks the Gate for the coder session slot; false: wait.
	Acquire(ctx context.Context, reqID string) (bool, error)
	// Release gives back the lease the stage held.
	Release(ctx context.Context, reqID string) error
	// Exec runs the stage handler of the machine state for the open run; a nil
	// event means the stage has nothing to report yet.
	Exec(ctx context.Context, reqID, runID, state string) (*model.Event, error)
	Model(role string) string
	Dir(runID string) string
	// Launched reports whether the run's process was started.
	Launched(runID string) bool
	// Finished cleans up an ended run: its directory goes, the evidence of a
	// failed run is kept first (D-086, D-108).
	Finished(runID, outcome string) error
}

// Exec is the blueprint executor.
type Exec struct {
	DB    *sqlite.DB
	Clock clock.Clock
	Life  *bpapply.Blueprint
	Host  Host
	// Harness is the harness name recorded on the runs of the model roles.
	Harness string
	// Tier gives the model tier of a session starting now (D-651,
	// meter.TierNow); nil is the normal tier.
	Tier func(context.Context, *sql.Tx) (string, error)
	// TierStarted records the tier of a session whose process started
	// (meter.TierStarted); nil records nothing.
	TierStarted func(context.Context, *sql.Tx, string) error
	// MaxTurns is the turn limit the coder session really runs with.
	MaxTurns int
	// Sessions keeps coder transcripts so the same session line resumes
	// (D-230); nil starts every coder run fresh.
	Sessions *Sessions
	// CheckLast is a title fragment: a requirement whose title holds it and that
	// waits in checking is stepped after all others, so with few check slots a
	// business check starts first (D-540). The wiring passes toolver.TitleMarker;
	// empty orders by id alone.
	CheckLast string
	// Log gets one line when a run ends as infra, with its reason (D-277); nil
	// logs nothing.
	Log *slog.Logger
}

// logRunEnd logs the end of an infra run with its kind and the reason kept in
// its note.
func (e *Exec) logRunEnd(reqID, runID, role string, ev model.Event, kind, note string) {
	if e.Log == nil || rows.OutcomeOf(ev.Name) != "infra" {
		return
	}
	e.Log.Warn("run end: "+runID+" infra", "req", reqID, "run", runID, "role", role, "outcome", "infra", "kind", kind, "event", ev.Name, "note", note)
}

// endWithoutEvent ends an infra run that the machine is not told about: the
// requirement stays in its state, nothing counts, and the next tick opens a
// fresh run (a lost transcript, D-277).
func (e *Exec) endWithoutEvent(ctx context.Context, id, runID, role, kind, note string, ev model.Event) error {
	if err := e.DB.Write(ctx, func(tx *sql.Tx) error {
		return e.endRun(ctx, tx, id, runID, role, "infra", note, ev.Usage)
	}); errors.Is(err, errRunKilled) {
		return nil
	} else if err != nil {
		return err
	}
	e.logRunEnd(id, runID, role, ev, kind, note)
	return errors.Join(e.Host.Finished(runID, "infra"), e.Host.Release(ctx, id))
}

// errRunKilled: the run was marked for killing while its stage worked, because
// the requirement moved on without it (D-720). What it reports is dropped; the
// scheduler's reclaim ends the run and gives its lease back.
var errRunKilled = errors.New("bpexec: the run was killed")

// endRun is the part of a run's end that every path shares: the run row (status,
// outcome, usage, note) and the cost booked to the requirement.
func (e *Exec) endRun(ctx context.Context, tx *sql.Tx, id, runID, role, outcome, note string, u model.Usage) error {
	usage, err := rows.UsageJSON(u)
	if err != nil {
		return err
	}
	res, err := tx.ExecContext(ctx, `UPDATE runs SET status = 'ended', ended_at = ?, outcome = ?, usage = ?, cmd_times = ?, note = ?, reserved = '[]'
		WHERE id = ? AND status IN ('pending', 'running')`,
		e.Clock.Now().UTC().Format(rows.TimeLayout), outcome, usage, nullIf(model.CmdRecord{CPUMS: u.CPUMS}.JSON()), nullIf(note), runID)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil || n == 0 {
		return cmp.Or(err, errRunKilled)
	}
	return fx.AddCost(ctx, tx, id, role, u.CostUSD)
}

// roleOf is the run role of a machine state that has one.
func roleOf(state string) (string, bool) {
	r, ok := map[string]string{
		blueprint.Coding: "coder", blueprint.Checking: "check", blueprint.Reviewing: "reviewer",
		blueprint.CIWait: "ci_watch", blueprint.Merging: "merge",
	}[state]
	return r, ok
}

// Tick advances every live blueprint requirement by at most one step and
// reports whether any did.
func (e *Exec) Tick(ctx context.Context) (bool, error) {
	if e == nil || e.Life == nil {
		return false, nil
	}
	if err := e.resumeFaults(ctx); err != nil {
		return false, err
	}
	ids, err := e.live(ctx)
	if err != nil {
		return false, err
	}
	if err := e.sweepSessions(ctx); err != nil {
		return false, err
	}
	progressed := false
	var errs []error
	for _, id := range ids {
		if !e.Host.Serves(id) {
			continue
		}
		did, err := e.step(ctx, id)
		progressed = progressed || did
		if err == nil {
			e.clearStuck(ctx, id)
		} else {
			e.trackStuck(ctx, id, err)
			// One requirement's failure must not stall the ones after it: the
			// loop goes on and every error is returned together for the log
			// (a failing stage handler is counted in bp.errs, see handlerError).
			errs = append(errs, fmt.Errorf("bpexec: %s: %w", id, err))
		}
	}
	return progressed, errors.Join(errs...)
}

// live is the requirements to step, in id order, except that a version-table
// requirement (its title carries CheckLast, toolver.TitleMarker) waiting in checking comes
// after every other one: the Tick asks for check slots in this order, so with
// few slots a business check starts before it (D-540). A check already running
// holds its lease and is not touched by the order.
func (e *Exec) live(ctx context.Context) ([]string, error) {
	return e.ids(ctx, `SELECT id FROM requirements WHERE flow = 'blueprint' AND status <> 'draft' AND COALESCE(json_extract(bp, '$.state'), 'drafted') NOT IN ('done', 'dropped', 'rejected', 'handed_off')
		ORDER BY (COALESCE(json_extract(bp, '$.state'), 'drafted') = 'checking' AND ?1 <> '' AND instr(COALESCE(json_extract(spec, '$.title'), ''), ?1) > 0), id`, e.CheckLast)
}

// view is what one Tick reads of a requirement.
type view struct {
	m      blueprint.Machine
	branch string
	parts  int       // the parts of a requirement bundle (D-593), 0 for an ordinary requirement
	deps   bool      // every prerequisite merged
	gone   bool      // some prerequisite will never merge
	due    time.Time // bp.due_at: when the wait bound of the state ends; zero when none
	// estLines is the estimate of the work being built, the bundle part's when
	// there is one; 0 without an estimate.
	estLines int
}

func (e *Exec) load(ctx context.Context, id string) (v view, err error) {
	err = e.DB.Read(ctx, func(tx *sql.Tx) error {
		var e error
		if v.m, e = fx.Load(ctx, tx, id); e != nil {
			return e
		}
		var due string
		if e = tx.QueryRowContext(ctx, `SELECT branch, COALESCE(json_extract(bp, '$.due_at'), ''), COALESCE(json_array_length(spec, '$.parts'), 0),
			COALESCE(json_extract(spec, '$.parts[' || COALESCE(json_extract(bp, '$.part_idx'), 0) || '].sizing.est_lines'), json_extract(spec, '$.sizing.est_lines'), 0)
			FROM requirements WHERE id = ?`, id).Scan(&v.branch, &due, &v.parts, &v.estLines); e != nil {
			return e
		}
		v.due, _ = time.Parse(rows.TimeLayout, due)
		ps, e := bpapply.PrereqStates(ctx, tx, id)
		v.deps = !slices.ContainsFunc(ps, func(p bpapply.Prereq) bool { return !p.Satisfied() })
		v.gone = slices.ContainsFunc(ps, bpapply.Prereq.Gone)
		return e
	})
	return
}

// errorsToInfra is how many handler errors in a row (in one state) count as an
// infra event.
const errorsToInfra = 3

// step does the one thing the requirement's state asks for.
func (e *Exec) step(ctx context.Context, id string) (bool, error) {
	v, err := e.load(ctx, id)
	if err != nil {
		return false, err
	}
	m := v.m
	// D-362 1: a passed ci_wait bound is not a blind "CI still running": the stage
	// reads GitHub with DeadlinePassed set (the host knows bp.due_at) and says
	// which it is: ci_progress, deadline_passed (no check run) or the verdict.
	if !v.due.IsZero() && !e.Clock.Now().Before(v.due) && m.State != blueprint.CIWait {
		return e.deadline(ctx, id, m.State)
	}
	switch m.State {
	case blueprint.Drafted:
		_, err := e.Life.Apply(ctx, id, blueprint.Event{Name: "draft_valid", Branch: v.branch, Parts: v.parts})
		return true, err
	case blueprint.Queued:
		return e.dispatch(ctx, id, v)
	case blueprint.Waiting:
		return e.waiting(ctx, id, v)
	}
	role, ok := roleOf(m.State)
	if !ok {
		return false, nil // a hold or a hand-off: only the owner (or the deadline) moves it
	}
	runID, mdl, started, err := e.openRun(ctx, id, role, v)
	if err != nil || runID == "" { // no run: the requirement moved on since load
		return false, err
	}
	dir := e.Host.Dir(runID)
	session := m.Active // the coder's session line
	modelRun := role == "coder"
	if modelRun {
		if _, err := os.Stat(filepath.Join(dir, "stdout.log")); err != nil { // not started yet
			if _, err := e.Sessions.Restore(dir, id, session, e.sessionRepo(ctx, id), mdl); err != nil {
				return false, err
			}
		}
	}
	ev, err := e.Host.Exec(ctx, id, runID, m.State)
	if cerr := e.commitLaunch(ctx, id, runID, role, v, started); cerr != nil {
		return false, cerr
	}
	lost := modelRun && ev != nil && err == nil && resumeLost(dir)
	if lost {
		// The harness could not find the transcript: forget it so the next run
		// starts fresh. This is the environment's fault, not a bad result.
		e.Sessions.Forget(id, session, mdl)
		why := "resume failed: no conversation found"
		var usage model.Usage
		if ev != nil {
			usage = ev.Usage
		}
		lostEv := model.Event{Name: model.EventInfra, Detail: why, Note: why, Usage: usage}
		return true, e.endWithoutEvent(ctx, id, runID, role, rows.InfraTranscriptLost, rows.InfraNote(lostEv, rows.InfraTranscriptLost), lostEv)
	} else if modelRun {
		if cerr := e.Sessions.Capture(dir, id, session, mdl); cerr != nil {
			return false, cerr
		}
	}
	if err != nil {
		return e.handlerError(ctx, id, runID, role, m.State, err)
	}
	if ev == nil {
		return false, nil
	}
	return e.finish(ctx, id, runID, role, m.State, *ev)
}

// dispatch asks for the coder slot once the prerequisites merged and sends
// dispatch; a slot that ends up unused goes back at once.
func (e *Exec) dispatch(ctx context.Context, id string, v view) (bool, error) {
	var err error
	ok := false
	if v.deps {
		if ok, err = e.Host.Acquire(ctx, id); err != nil {
			return false, err
		}
	}
	out, err := e.Life.Apply(ctx, id, blueprint.Event{Name: "dispatch", DepsDone: v.deps, LeaseOK: ok, SessionID: dispatchSessionID(id, v.m)})
	if ok && (err != nil || out.To != blueprint.Coding) {
		// held back (cost cap), waiting, or the transition failed: the slot is not used
		if rerr := e.Host.Release(ctx, id); rerr != nil {
			err = errors.Join(err, rerr)
		}
	}
	return true, err
}

// dispatchSessionID names the session a dispatch would start: the coder's n-th session.
func dispatchSessionID(id string, m blueprint.Machine) string {
	return fmt.Sprintf("%s-s%d", id, len(m.SessionIDs)+1)
}

// waiting resumes a requirement whose wait ended by itself: its prerequisites
// merged (or one is gone), or a session slot is free again (B10-B12).
func (e *Exec) waiting(ctx context.Context, id string, v view) (bool, error) {
	var ev blueprint.Event
	switch v.m.Reason {
	case "deps":
		switch {
		case v.gone:
			ev.Name = "dep_dropped"
		case v.deps:
			ev.Name = "deps_done"
		default:
			return false, nil
		}
	case "quota":
		ok, err := e.Host.Acquire(ctx, id)
		if err != nil || !ok {
			return false, err
		}
		ev.Name = "lease_granted"
	case "infra", "access", "base_red", "ci_quota":
		if v.due.IsZero() { // the deadline was lost (D-251): heal by treating it as passed (D-252)
			return e.deadline(ctx, id, blueprint.Waiting)
		}
		return false, nil // waits for its deadline
	default:
		return false, nil
	}
	_, err := e.Life.Apply(ctx, id, ev)
	return true, err
}

// deadline sends the event a passed wait bound means in state.
func (e *Exec) deadline(ctx context.Context, id, state string) (bool, error) {
	_, err := e.Life.Apply(ctx, id, blueprint.Event{Name: "deadline_passed", Detail: "wait bound of " + state + " passed"})
	return true, err
}

// handlerError counts the stage handler's errors in a row in bp.errs (any
// transition rewrites bp and so clears it); the third becomes an infra event,
// which backs off and finally hands off (B27 and its siblings).
func (e *Exec) handlerError(ctx context.Context, id, runID, role, state string, herr error) (bool, error) {
	var n int
	if err := e.DB.Write(ctx, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, `UPDATE requirements SET bp = json_set(bp, '$.errs', COALESCE(json_extract(bp, '$.errs'), 0) + 1)
			WHERE id = ? RETURNING json_extract(bp, '$.errs')`, id).Scan(&n)
	}); err != nil {
		return false, err
	}
	if reason, ok := model.ActionReason(herr); ok && (state == blueprint.CIWait || state == blueprint.Merging) {
		// D-266: only a person can fix it (the PR was closed, a workflow waits for
		// approval): retrying is useless, so hand off now with the reason.
		return e.finish(ctx, id, runID, role, state, model.Event{Name: model.EventNeedsAction, Detail: reason, Note: herr.Error()})
	}
	if n < errorsToInfra {
		return false, nil // retried next Tick
	}
	return e.finish(ctx, id, runID, role, state, model.Event{Name: model.EventInfra, Detail: herr.Error(), Note: "handler error (" + strconv.Itoa(n) + " in a row): " + herr.Error()})
}

// finish applies the stage's event and, in the same transaction, ends the run
// and books its cost and merged pull request.
func (e *Exec) finish(ctx context.Context, id, runID, role, state string, ev model.Event) (bool, error) {
	bev, ok := e.eventOf(state, e.Host.Dir(runID), ev)
	if !ok {
		return false, nil
	}
	// The transition, the end of the run, its cost and the merged pull request
	// are one transaction: a crash leaves either all of it or none, so a run
	// is never replayed against a state that already moved on (D-229 3, D-233).
	outcome := rows.OutcomeOf(ev.Name)
	note, kind := rows.RunNote(ev), ""
	if outcome == "infra" { // D-277: an infra run always says why; out of turns is not a crash (D-251)
		kind, note = rows.InfraRecord(ev, bev.Name == "max_turns")
	}
	book := func(tx *sql.Tx) error {
		if err := e.endRun(ctx, tx, id, runID, role, outcome, note, ev.Usage); err != nil {
			return err
		}
		if role == "check" {
			if err := e.recordCheck(ctx, tx, id, runID); err != nil {
				return err
			}
		}
		if ev.Name == model.EventMerged { // what a prerequisite's merged state reads
			if _, err := tx.ExecContext(ctx, `UPDATE pull_requests SET state = 'merged' WHERE req_id = ?`, id); err != nil {
				return err
			}
			// D-331: the requirement is complete when its commit is live; the keeper's
			// deploy report and the path rules (internal/report/livetrack) decide that.
			files, _ := json.Marshal(append([]string{}, ev.Files...))
			if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO req_live (req_id, project, merged_at, merge_sha, files) VALUES (?, ?, ?, ?, ?)`,
				id, model.ProjectOf(id), e.Clock.Now().UTC().Format(rows.TimeLayout), ev.Head, string(files)); err != nil {
				return err
			}
		}
		// D-194 2: the first CI verdict of the pull request is kept once; a
		// failure without CI timing (a conflict, a stale head) says nothing about CI.
		if first := map[string]string{model.EventL1Pass: "pass", model.EventL1Fail: "fail"}[ev.Name]; state == blueprint.CIWait && first != "" && (ev.Name == model.EventL1Pass || ev.CI != nil) {
			if _, err := tx.ExecContext(ctx, `UPDATE pull_requests SET first_ci = ? WHERE req_id = ? AND first_ci IS NULL`, first, id); err != nil {
				return err
			}
		}
		return nil
	}
	out, err := e.Life.ApplyRun(ctx, id, bev, book)
	switch {
	case errors.Is(err, errRunKilled):
		return true, nil
	case errors.Is(err, blueprint.ErrInvalid) && bev.Name == "coder_ok":
		// B20: failed L0 commands the result's waiver does not cover are a bad result.
		_, err = e.Life.ApplyRun(ctx, id, blueprint.Event{Name: "bad_result", Detail: err.Error()}, book)
	case errors.Is(err, blueprint.ErrNotApplicable):
		// D-289: the run has exited, so an event the table has no row for would
		// leave it running for ever (every Tick failing the same way). End it and
		// hand off, naming the event.
		why := fmt.Sprintf("unexpected event %s in %s: %s", ev.Name, state, cmp.Or(ev.Detail, ev.Note))
		_, err = e.Life.ApplyRun(ctx, id, blueprint.Event{Name: "unexpected", Detail: why, Turns: bev.Turns}, book)
	}
	if err != nil {
		return true, err
	}
	if bev.Name == model.EventSpecConflict && out.To == blueprint.HandedOff {
		e.resumeStalePrereq(ctx, id, bev.Detail) // D-512
	}
	e.logRunEnd(id, runID, role, ev, kind, note)
	return true, errors.Join(e.Host.Finished(runID, rows.OutcomeOf(ev.Name)), e.Host.Release(ctx, id))
}

// eventNames maps the stage handlers' event names to the machine's.
func eventNames() map[string]string {
	return map[string]string{
		model.EventRunOK: "coder_ok", model.EventL1Pass: "ci_pass", model.EventL1Fail: "ci_fail",
		model.EventSessionSilent: "silent", model.EventNeedsRereview: "base_moved",
	}
}

// eventOf is the machine event of a stage event; events the machine has no row
// for (lease waits, handler errors) are not events of it.
func (e *Exec) eventOf(state, runDir string, ev model.Event) (blueprint.Event, bool) {
	switch ev.Name {
	case model.EventLeaseWait, model.EventTickError, model.EventTickOK:
		return blueprint.Event{}, false
	case model.EventNeedsAction:
		if state != blueprint.CIWait && state != blueprint.Merging { // D-266: B81 only
			return blueprint.Event{}, false
		}
	}
	b := bpapply.EventOf(ev)
	if n, ok := eventNames()[ev.Name]; ok {
		b.Name = n
	}
	b.Signature = signature(ev)
	if b.Name == "coder_ok" {
		b.L0Failed, b.Waiver = l0Facts(runDir)
	}
	// A coder that ran out of turns leaves no result: a clean exit reads as
	// bad_result, a non-zero one (claude -p on error_max_turns) as infra; its
	// turns (from Usage) tell them from the real thing (D-251).
	if state == blueprint.Coding && (ev.Name == model.EventBadResult || ev.Name == model.EventInfra) && e.MaxTurns > 0 && ev.Usage.Turns >= e.MaxTurns {
		b.Name = "max_turns"
	}
	return b, true
}

// signature identifies a failure for the repeat check (inv: the same failure twice hands off).
func signature(ev model.Event) string {
	if ev.Name != model.EventCheckFail && ev.Name != model.EventReviewChanges && ev.Name != model.EventL1Fail && ev.Name != model.EventMergeConflict && ev.Name != model.EventMergeBackConfl {
		return ""
	}
	parts := slices.Clone(ev.FailingTests)
	for _, f := range ev.Findings {
		parts = append(parts, f.Path+":"+f.Problem)
	}
	slices.Sort(parts)
	// The failure reason belongs in the signature (D-138 1): two different
	// failures of one check are not the same failure (D-454 4).
	sum := sha256.Sum256([]byte(ev.Name + "|" + strings.Join(parts, "|") + ev.Detail + "|" + decide.FailureReason(reasonLog(ev.LogTail))))
	return hex.EncodeToString(sum[:8])
}

// reasonLog drops the "acceptance <id> failed: <command>" header line an
// acceptance failure starts with: it names the item, not why it failed, and
// would otherwise be every acceptance failure's first reason line (D-454 4).
func reasonLog(tail string) string {
	first, rest, ok := strings.Cut(tail, "\n")
	if ok && strings.HasPrefix(first, "acceptance ") && strings.Contains(first, " failed: ") {
		return rest
	}
	return tail
}

// openRun returns the open run of role, the model it runs with and whether its
// process is already recorded as started, creating the run when there is none (the first entry to the
// state, or a restart that lost the stage's in-memory work). A run whose process
// was not launched takes the tier in effect now; a launched one keeps what it
// was started with (D-651). It returns no id when the requirement left v's state (D-720).
func (e *Exec) openRun(ctx context.Context, reqID, role string, v view) (id, mdl string, started bool, err error) {
	err = e.DB.Write(ctx, func(tx *sql.Tx) error {
		var status string
		if now, err := fx.Load(ctx, tx, reqID); err != nil || now.State != v.m.State {
			return err
		}
		err := tx.QueryRowContext(ctx, `SELECT id, status, COALESCE(model, ''), pid IS NOT NULL FROM runs WHERE req_id = ? AND role = ? AND step_id IS NULL AND status IN ('pending', 'running')`, reqID, role).Scan(&id, &status, &mdl, &started)
		found := err == nil
		if err != nil && err != sql.ErrNoRows {
			return err
		}
		model := role == "coder" || role == "reviewer"
		if found && (!model || status == "running" || e.Host.Launched(id)) {
			return nil
		}
		var l launch
		var harness any
		if model {
			if l, err = e.launch(ctx, tx, role, v); err != nil {
				return err
			}
			mdl, harness = l.model, nullIf(e.Harness)
		}
		if found {
			_, err = tx.ExecContext(ctx, `UPDATE runs SET model = ?, tier = ? WHERE id = ?`, nullIf(l.model), l.tier, id)
			return err
		}
		var n int
		if err := tx.QueryRowContext(ctx, `INSERT INTO id_seq (name, next) VALUES ('run', 2) ON CONFLICT (name) DO UPDATE SET next = next + 1 RETURNING next - 1`).Scan(&n); err != nil {
			return err
		}
		id = "r" + strconv.FormatInt(int64(n), 36)
		_, err = tx.ExecContext(ctx, `INSERT INTO runs (id, req_id, step_id, role, status, model, tier, scope, spec_version, harness, dir, config_rev, input, started_at)
			VALUES (?, ?, NULL, ?, 'pending', ?, ?, 'requirement', (SELECT spec_version FROM requirements WHERE id = ?), ?, ?, 0, '{}', ?)`,
			id, reqID, role, nullIf(l.model), nullIf(l.tier), reqID, harness, e.Host.Dir(id), e.Clock.Now().UTC().Format(rows.TimeLayout))
		return err
	})
	return id, mdl, started && e.Host.Launched(id), err
}

func nullIf(s string) any {
	if s == "" {
		return nil
	}
	return s
}

// sweepSessions drops the stored sessions of requirements that are merged,
// dropped or gone (D-230).
func (e *Exec) sweepSessions(ctx context.Context) error {
	if e.Sessions == nil {
		return nil
	}
	return e.Sessions.Sweep(func(id string) bool {
		var state string
		err := e.DB.Read(ctx, func(tx *sql.Tx) error {
			return tx.QueryRowContext(ctx, `SELECT COALESCE(json_extract(bp, '$.state'), 'drafted') FROM requirements WHERE id = ? AND flow = 'blueprint'`, id).Scan(&state)
		})
		if errors.Is(err, sql.ErrNoRows) {
			return false
		}
		return err != nil || !slices.Contains([]string{blueprint.Done, blueprint.Dropped, blueprint.Rejected}, state)
	})
}
