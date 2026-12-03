package sched

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/pipeline/lifecycle"
	"github.com/andrewrong/foreman/internal/pipeline/recover"
	rw "github.com/andrewrong/foreman/internal/pipeline/sched/rows"
	"github.com/andrewrong/foreman/internal/pipeline/state"
	"github.com/andrewrong/foreman/internal/resource/gate"
	"github.com/andrewrong/foreman/internal/spec/model"
)

// reconcile runs the reconciler action of every step that has one:
// running(code|check|review|merge) and waiting(ci).
func (s *Scheduler) reconcile(ctx context.Context) (bool, error) {
	var todo []stepRow
	running, err := s.stepsIn(ctx, "running")
	if err != nil {
		return false, err
	}
	todo = append(todo, running...)
	waiting, err := s.stepsIn(ctx, "waiting")
	if err != nil {
		return false, err
	}
	for _, st := range waiting {
		if st.Reason == "ci" && st.Type == "integrate" && st.Stage == "check" {
			todo = append(todo, st)
		}
	}
	active := map[string]bool{}
	for _, st := range todo {
		active[st.ID] = true
	}
	for _, st := range waiting {
		active[st.ID] = active[st.ID] || (st.Reason == "quota" && st.Stage == "merge")
	}
	if err := s.bpActive(ctx, active); err != nil {
		return false, err
	}
	s.prunePolls(active)
	s.pruneChecks(active)
	// One step that fails does not hold the others back: its error is
	// reported and the next step is driven (2026-11-30: one bad review result
	// stopped every requirement).
	progressed := false
	var errs []error
	for _, st := range todo {
		did, err := s.reconcileStep(ctx, st)
		progressed = progressed || did
		if err != nil {
			errs = append(errs, err)
		}
	}
	return progressed, errors.Join(errs...)
}

func (s *Scheduler) reconcileStep(ctx context.Context, st stepRow) (bool, error) {
	if !s.opens(st.ReqID) { // D-127: no Run is driven, no push, no PR while the project is not served
		return false, nil
	}
	run, ok, err := s.currentRun(ctx, st.ID)
	if err != nil || !ok {
		return false, err
	}
	req, err := s.loadReq(ctx, st.ReqID)
	if err != nil {
		return false, err
	}
	if s.halted() && (st.State == "waiting" || st.Stage == "merge" || st.Stage == "check") {
		// Drain or breaker (D-148, D-151, D-163): a Run of foremand's own (ci_watch, merge, an L0 left running by
		// a first error) has no process to wait for: back to pending, driven again once the hold lifts or on restart.
		s.dropCheck(run.ID)
		return true, s.setRunStatus(ctx, run.ID, "running", "pending")
	}
	s.logRunStart(run, st.ReqID, st.ID)
	out := s.execute(ctx, st, req, run)
	ev := out.Event
	if out.Err != nil { // the one place a handler error becomes an event (D-151)
		e := s.errorEvent(st, out.Err)
		ev = &e
	} else if ev == nil && st.TickErrors > 0 && !out.Idle { // a Tick that only waited is not progress (D-193)
		ev = &model.Event{Name: model.EventTickOK}
	}
	if ev == nil { // L1 still running, or the Gate asked to wait: try again next Tick
		return true, nil
	}
	if err := s.recordFacts(ctx, st, *ev); err != nil {
		return true, err
	}
	all, err := s.stepsOf(ctx, st.ReqID)
	if err != nil {
		return true, err
	}
	se, err := s.stateEvent(*ev, singleStep(all), run.ID)
	if err != nil {
		return true, err
	}
	res, err := s.apply(ctx, st.ID, se)
	if err != nil {
		return true, err
	}
	if res.Ignored || staysPut(*ev, st, res) {
		// S37, S38, S45, S48, S91, S94: the deadline was extended or the error counted and the
		// step keeps its state; the Run and the lease it holds (the merge slot) go on. A first
		// error is still reported to the loop's log.
		if ev.Name == model.EventTickError {
			if st.Stage == "merge" { // the merge slot is not kept while the error waits for its retry (D-193)
				if lease := s.takeLease(st.ID); lease != nil {
					_ = s.settle(ctx, lease)
				}
			}
			return true, fmt.Errorf("sched: %s of %s: %w", stageRole(st.Type, st.Stage), st.ID, out.Err)
		}
		return true, nil
	}
	if ev.Name == model.EventTickError && res.To.State == "waiting" { // the second identical error: infra or hold (S92, S93b, S95, S96b), reported once
		ev = &model.Event{Name: model.EventInfra, Detail: model.TickErrorPrefix + ev.Detail}
	}
	s.logRunEnd(run.ID, *ev)
	s.recordUsage(ctx, run.ID, ev.Usage)
	s.failedEvent(ctx, run, st, *ev)
	// The step and its Run changed in one transaction. What follows cannot join it and is
	// idempotent: the lease goes back, and the run directory (D-086), which a failure here
	// leaves for the startup sweep.
	var errs []error
	if lease := s.takeLease(st.ID); lease != nil {
		errs = append(errs, s.settle(ctx, lease))
	}
	errs = append(errs, s.removeRunFiles(run.ID, lifecycle.OutcomeOf(ev.Name)))
	return true, errors.Join(errs...)
}

// errorEvent is the event of a handler error: needs_action when the handler tagged it as one
// only a person can fix, else tick_error (D-151). The texts are redacted.
func (s *Scheduler) errorEvent(st stepRow, err error) model.Event {
	if reason, ok := model.ActionReason(err); ok {
		return model.Event{Name: model.EventNeedsAction, Detail: recover.Redact("步骤 " + st.ID + " 需要处理：" + reason)}
	}
	return model.Event{Name: model.EventTickError, Detail: recover.Redact(err.Error()), Deterministic: deterministic(err)}
}

// staysPut reports whether an event left the step where it was: the deadline
// extensions ci_progress and lease_wait below their cap.
func staysPut(ev model.Event, st stepRow, out state.Outcome) bool {
	if ev.Name != model.EventCIProgress && ev.Name != model.EventLeaseWait && ev.Name != model.EventTickError {
		return false
	}
	return out.To.State == st.State && out.To.Stage == st.Stage && out.To.Reason == st.Reason
}

// Handler time limits (D-151): a hung handler must not freeze the Tick. The L0 run is the long one; the
// rest talk to git and GitHub.
const (
	checkTimeout = time.Hour
	netTimeout   = 15 * time.Minute
	freshLimit   = 2 * time.Minute // the forge freshness probe at the start of a Tick (D-202)
)

// execute performs the stage action of a step. An Outcome with neither event nor error means
// "nothing to report yet". It has no error return: every error rides in the Outcome.
func (s *Scheduler) execute(ctx context.Context, st stepRow, req reqRow, run runRow) model.Outcome {
	limit := netTimeout // the L0 run has its own limit, checkTimeout, in driveCheck (D-202)
	ctx, cancel := clock.WithTimeout(ctx, s.d.Clock, limit)
	defer cancel()
	var out model.Outcome
	switch {
	case st.State == "waiting": // integrate, waiting(ci)
		out = s.runIntegrate(ctx, st, req, run)
	case st.Stage == "merge":
		out = s.runMerge(ctx, st, req, run)
	case st.Stage == "check":
		out = s.runCheck(ctx, st, req, run)
	case st.Stage == "plan":
		out = s.runPlan(ctx, st, req, run)
	case st.Stage == "code":
		out = s.runCode(ctx, st, req, run)
	case st.Stage == "review":
		out = s.runReview(ctx, st, req, run)
	default:
		out.Err = fmt.Errorf("no reconciler action for running(%s) of type %s", st.Stage, st.Type)
	}
	if out.Err != nil && errors.Is(context.Cause(ctx), context.DeadlineExceeded) {
		out.Err = fmt.Errorf("handler timed out after %s: %w", limit, out.Err)
	}
	return out
}

func (s *Scheduler) runDir(runID string) string { return filepath.Join(s.d.Home, "runs", runID) }

// leaseFor returns the lease held since dispatch; after a restart none is
// held and a fresh one is requested (nil lease: the Gate says wait).
func (s *Scheduler) leaseFor(ctx context.Context, st stepRow, req reqRow) (*gate.Lease, error) {
	if l := s.peekLease(st.ID); l != nil {
		return l, nil
	}
	dec, err := s.d.Gate.Acquire(ctx, s.demand(st, req))
	if err != nil || !dec.Allowed() {
		return nil, err
	}
	if err := s.holdRun(ctx, st.ID, dec.Lease); err != nil {
		return nil, err
	}
	return dec.Lease, nil
}

// sessionJob builds the Run of a session stage.
func (s *Scheduler) sessionJob(ctx context.Context, st stepRow, req reqRow, run runRow, role, repo string, lease *gate.Lease) (SessionJob, error) {
	brief, err := s.contextInput(ctx, st, req, role)
	if err != nil {
		return SessionJob{}, err
	}
	return SessionJob{RunID: run.ID, StepID: st.ID, Role: role, Model: run.Model, RunDir: s.runDir(run.ID),
		SessionRepo: repo, Acceptance: st.Acceptance, Brief: brief, Lease: lease}, nil
}

// leaseWait is the Outcome of a handler that could not get its lease: an error, or (nil lease, no
// error) the Gate asking to wait, which is not progress (D-193).
func leaseWait(err error) model.Outcome { return model.Outcome{Err: err, Idle: err == nil} }

// fail is the Outcome of a handler that stopped on an error.
func fail(err error) model.Outcome { return model.Outcome{Err: err} }

// session is the Outcome of a driven session: an event once it is done.
func session(ev model.Event, done bool, err error) model.Outcome {
	if err != nil || !done {
		return fail(err) // session starting or running: look again next Tick
	}
	return model.Outcome{Event: &ev}
}

func (s *Scheduler) runCode(ctx context.Context, st stepRow, req reqRow, run runRow) model.Outcome {
	lease, err := s.leaseFor(ctx, st, req)
	if err != nil || lease == nil {
		return leaseWait(err)
	}
	repo, err := s.ensureSessionRepo(ctx, req)
	if err != nil {
		return fail(err)
	}
	job, err := s.sessionJob(ctx, st, req, run, RoleCoder, repo, lease)
	if err != nil {
		return fail(err)
	}
	p, err := s.pjOf(req.ID)
	if err != nil {
		return fail(err)
	}
	return session(s.driveSession(ctx, p.Code, job))
}

func (s *Scheduler) runReview(ctx context.Context, st stepRow, req reqRow, run runRow) model.Outcome {
	lease, err := s.leaseFor(ctx, st, req)
	if err != nil || lease == nil {
		return leaseWait(err)
	}
	job, err := s.sessionJob(ctx, st, req, run, RoleReviewer, req.SessionRepo, lease)
	if err != nil {
		return fail(err)
	}
	if st.Type != "integrate" {
		job.MergeBack = &MergeBack{ReqID: req.ID, StepID: st.ID, SessionRepo: req.SessionRepo,
			SessionBranch: req.Branch, Subject: firstLine(st.Goal)}
	}
	p, err := s.pjOf(req.ID)
	if err != nil {
		return fail(err)
	}
	out := session(s.driveSession(ctx, p.Review, job))
	if out.Event != nil { // D-162: cost is compared with the size of the diff the reviewer got
		out.Event.Usage.DiffBytes, out.Event.Usage.DiffCut = job.Brief.DiffBytes, job.Brief.Truncated
	}
	return out
}

func (s *Scheduler) runCheck(ctx context.Context, st stepRow, req reqRow, run runRow) model.Outcome {
	if s.halted() {
		return model.Outcome{Idle: true} // D-110 1: no new L0 while the breaker is open
	}
	if lease, err := s.leaseFor(ctx, st, req); err != nil || lease == nil {
		return leaseWait(err) // Gate wait: try again next Tick
	}
	p, err := s.pjOf(req.ID)
	if err != nil {
		return fail(err)
	}
	if err := s.markRunning(ctx, run.ID); err != nil { // D-148: running only once the L0 starts
		return fail(err)
	}
	job := CheckJob{RunID: run.ID, StepID: st.ID, SessionRepo: req.SessionRepo, SessionBranch: req.Branch, RunDir: s.runDir(run.ID), Acceptance: rw.ExecutableAcceptance(req.Spec.Outcome, st.Acceptance)}
	if job.TestsFrom, err = s.planHead(ctx, req.ID); err != nil {
		return fail(err)
	}
	if st.Type == "fix" { // S41f: a fix step the integrate review follows is merged back by its check, without a review of its own (D-162)
		all, err := s.stepsOf(ctx, st.ReqID)
		if err != nil {
			return fail(err)
		}
		if singleStep(all) == "many" {
			job.MergeBack = &MergeBack{ReqID: req.ID, StepID: st.ID, SessionRepo: req.SessionRepo, SessionBranch: req.Branch, Subject: firstLine(st.Goal)}
		}
	}
	return s.driveCheck(ctx, p.Check, job) // D-202: the L0 run never blocks the Tick
}

func (s *Scheduler) runIntegrate(ctx context.Context, st stepRow, req reqRow, run runRow) model.Outcome {
	row, err := s.loadPRRow(ctx, req.ID)
	if err != nil {
		return fail(err)
	}
	p, err := s.pjOf(req.ID)
	if err != nil {
		return fail(err)
	}
	if err := s.markRunning(ctx, run.ID); err != nil { // D-148: after the loads, so a failed load leaves nothing running
		return fail(err)
	}
	res, err := p.Integrate.Run(ctx, IntegrateJob{ReqID: req.ID, Title: req.Spec.Title, Body: req.Spec.Goal, PR: row.Number,
		Call: s.opsCall(req, st), DeadlinePassed: s.deadlinePassed(st), Reruns: row.Reruns,
		PushedHead: s.pushedHead(st.ID), PollDue: s.pollDue(st, pollCI), SessionRepo: req.SessionRepo,
		MarkRerun: func(ctx context.Context, head string) error { return s.markRerun(ctx, req.ID, head) }})
	// D-119: a new push or a new pull request restarts the 60s interval.
	if res.Pushed {
		s.setPushed(st.ID, pollCI, res.Head)
		s.pollRestart(st.ID, pollCI)
	}
	if res.Polled {
		s.pollMark(st.ID, pollCI, res.PR != row.Number || (row.Head != "" && res.Head != row.Head))
	}
	if res.PR > 0 {
		if serr := s.savePR(ctx, req, res.PR, res.Head); serr != nil {
			return fail(errors.Join(err, serr))
		}
	}
	// PollDue false and no push: nothing was asked of the forge, so this Tick only waited (D-193).
	idle := err == nil && res.Event == nil && !res.Polled && !res.Pushed
	return model.Outcome{Event: res.Event, Err: err, Idle: idle}
}

func (s *Scheduler) runMerge(ctx context.Context, st stepRow, req reqRow, run runRow) model.Outcome {
	lease, err := s.leaseFor(ctx, st, req)
	if err == nil && lease == nil && s.pollDue(st, pollMerge) {
		// The merge slot was given back (D-193) or lost in a restart, and the base-health
		// reading the Gate wants may have gone stale meanwhile; only a poll renews it, so
		// without one the step would wait for ever. At most once per interval (D-119 1).
		s.refreshBase(ctx, req, st)
		if lease, err = s.leaseFor(ctx, st, req); err == nil && lease == nil {
			s.pollMark(st.ID, pollMerge, false)
		}
	}
	if err != nil || lease == nil {
		return leaseWait(err) // no merge slot / base health yet: never merge without them
	}
	if !s.pollDue(st, pollMerge) {
		return model.Outcome{Idle: true} // D-119 1: the merge path polls GitHub, at most once per interval
	}
	row, err := s.loadPRRow(ctx, req.ID)
	if err != nil {
		return fail(err)
	}
	if row.Number == 0 {
		return fail(model.NeedsAction("该步骤走到合并时没有 pull request；请检查需求分支与 PR 是否被手动删除或关闭，处理后用 foreman resume 继续",
			fmt.Errorf("integrate step %s reached merge without a pull request", st.ID)))
	}
	p, err := s.pjOf(req.ID)
	if err != nil {
		return fail(err)
	}
	if err := s.markRunning(ctx, run.ID); err != nil {
		return fail(err)
	}
	res, err := p.Merge.Run(ctx, MergeJob{ReqID: req.ID, PR: row.Number, Head: row.Head, Call: s.opsCall(req, st),
		LastReviewed: row.LastReviewed, GuardrailApproved: row.GuardrailApproved, Reruns: row.Reruns,
		MarkRerun:      func(ctx context.Context, head string) error { return s.markRerun(ctx, req.ID, head) },
		DeadlinePassed: s.deadlinePassed(st)})
	for _, w := range res.Warnings {
		s.logf("%s", w)
	}
	s.pollMark(st.ID, pollMerge, res.Head != "" && res.Head != row.Head)
	// The head moves under update-branch; the merge pins it and S43 reads it
	// back as last_reviewed_sha, so it is stored before any event is applied.
	if res.Head != "" && res.Head != row.Head {
		if serr := s.saveHead(ctx, req.ID, res.Head); serr != nil {
			return fail(errors.Join(err, serr))
		}
	}
	return model.Outcome{Event: res.Event, Err: err}
}

// deadlinePassed: the deadline of the step's current state has passed.
func (s *Scheduler) deadlinePassed(st stepRow) bool {
	return !st.Deadline.IsZero() && !s.d.Clock.Now().Before(st.Deadline)
}

// stateEvent converts a stage event value into the Transition input; runID is the Run the
// event ends when the step leaves its state (the same transaction, D-151).
func (s *Scheduler) stateEvent(ev model.Event, single, runID string) (state.Event, error) {
	out := state.Event{Name: ev.Name, Head: ev.Head, Detail: ev.Detail, FailingTests: ev.FailingTests, LogTail: ev.LogTail, Defect: ev.Defect, CI: ev.CI != nil}
	usage, err := rw.UsageJSON(ev.Usage)
	if err != nil {
		return out, err
	}
	u, _ := usage.(string)
	out.RunEnd = &state.RunEnd{RunID: runID, Outcome: lifecycle.OutcomeOf(ev.Name), Usage: u, Note: lifecycle.RunNote(ev)}
	switch ev.Name {
	case model.EventGuardrailHit:
		out.Ask = &state.AskContent{HItem: "H6", What: "The pull request changes guardrail paths and needs your approval before it is merged",
			Changes: "Granting approves this head only; a new head asks again", Checked: ev.Detail, Options: state.GuardrailOptions()}
	case model.EventNeedsAction:
		out.Ask = &state.AskContent{HItem: "H7", What: ev.Detail, Changes: "resume：处理好之后重新派发该步骤；drop_step 放弃该步骤；drop 终止需求",
			Checked: "处理器报告了只有人能解决的错误，没有重试，也没有等退避"}
	case model.EventTickError:
		out.ErrSig = errorSignature(ev.Detail, ev.Deterministic)
	case model.EventL1Pass, model.EventCheckPass:
		out.SingleStep = single
	}
	for _, f := range ev.Findings {
		out.Findings = append(out.Findings, state.FindingIn{Severity: f.Severity, Path: f.Path, Line: f.Line,
			Problem: f.Problem, CloseWhen: f.CloseWhen})
	}
	return out, nil
}

// recordFacts stores what an event learned in rows Transition does not own:
// the pull request, the squashed commit of a step, the last L0 sha.
func (s *Scheduler) recordFacts(ctx context.Context, st stepRow, ev model.Event) error {
	return s.d.DB.Write(ctx, func(tx *sql.Tx) error {
		switch ev.Name {
		case model.EventCheckPass:
			if ev.Merged != "" { // S41f: the check merged the step back; its commit is the merge-back commit
				_, err := tx.ExecContext(ctx, `UPDATE steps SET commit_sha = ? WHERE id = ?`, ev.Merged, st.ID)
				return err
			}
			_, err := tx.ExecContext(ctx, `UPDATE requirements SET last_l0_sha = ? WHERE id = ?`, ev.Head, st.ReqID)
			return err
		case model.EventReviewApprove:
			if st.Type == "integrate" {
				return nil
			}
			_, err := tx.ExecContext(ctx, `UPDATE steps SET commit_sha = ? WHERE id = ?`, ev.Head, st.ID)
			return err
		case model.EventMerged:
			_, err := tx.ExecContext(ctx, `UPDATE pull_requests SET state = 'merged' WHERE req_id = ?`, st.ReqID)
			return err
		}
		return nil
	})
}

func firstLine(s string) string {
	line, _, _ := strings.Cut(strings.TrimSpace(s), "\n")
	return line
}

// removeRunFiles deletes the Run's directory and its short TMPDIR (D-086,
// D-102) once its results are committed; a Run whose outcome is not "ok"
// first has its evidence moved to runs-failed/ (D-108).
func (s *Scheduler) removeRunFiles(runID, outcome string) error {
	if outcome != "ok" { // D-108: keep the evidence of a failed Run before it goes
		if err := recover.KeepFailedRun(s.d.Home, runID, s.d.Clock.Now()); err != nil {
			s.logf("keep evidence of failed run %s: %v", runID, err)
		}
	}
	if outcome == "ok" && s.d.Watch.KeepOK > 0 { // D-141 5: calibration material
		if err := recover.KeepOKStream(s.d.Home, runID, s.d.Clock.Now(), s.d.Watch.KeepOK); err != nil {
			s.logf("keep stream of run %s: %v", runID, err)
		}
	}
	err := recover.RemoveRunDir(s.d.Home, runID)
	if terr := recover.RemoveShortTmp(s.d.TmpRoot, s.runDir(runID)); err == nil {
		err = terr
	}
	return err
}
