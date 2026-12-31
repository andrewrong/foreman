package sched

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/pipeline/recover"
	rw "github.com/andrewrong/foreman/internal/pipeline/sched/rows"
	"github.com/andrewrong/foreman/internal/resource/gate"
	"github.com/andrewrong/foreman/internal/spec/model"
)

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
	return s.requeueOnVolume(ctx, st, run, out)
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
		if err == nil {
			s.rememberGate(st.ID, gateReason(dec.Wait))
		}
		return nil, err
	}
	s.rememberGate(st.ID, "")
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
	return SessionJob{RunID: run.ID, StepID: st.ID, Role: role, Model: run.Model, Effort: run.Effort, RunDir: s.runDir(run.ID),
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
	s.adoptRemote(ctx, p, req, repo, job.RunDir, run.ID)
	s.syncBase(ctx, p, req, repo, job.RunDir, run.ID)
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
		// D-110 1: no new L0 while the breaker is open or the daemon drains. A drain
		// alone still collects an L0 run already executing, so its result is recorded
		// as outside a drain instead of being discarded at the limit (D-533).
		if s.breakerOpen() || !s.checkInFlight(run.ID) {
			return model.Outcome{Idle: true}
		}
		p, err := s.pjOf(req.ID)
		if err != nil {
			return fail(err)
		}
		return s.driveCheck(ctx, p.Check, CheckJob{RunID: run.ID, StepID: st.ID}) // the entry exists: nothing starts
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
	job.CIItems = rw.CIItems(req.Spec.Outcome, st.Acceptance)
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
	var coverage []rw.AccText
	if st.CoverTable {
		for _, a := range req.Spec.Outcome {
			coverage = append(coverage, rw.AccText{ID: a.ID, Text: a.EARS})
		}
	}
	res, err := p.Integrate.Run(ctx, IntegrateJob{Coverage: coverage, CIJobs: s.ciJobs(req), ReqID: req.ID, Title: req.Spec.Title, Body: req.Spec.Goal, PR: row.Number,
		Call: s.opsCall(req, st), DeadlinePassed: s.deadlinePassed(st), Reruns: row.Reruns,
		RerunAt: row.RerunAt, ReworkedAt: row.ReworkedAt, Now: s.d.Clock.Now(),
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
	if err == nil {
		err = s.recordGateWait(ctx, st.ID, run.ID) // D-358: say why the merge waits, or drop the note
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
	claimed := false
	res, err := p.Merge.Run(ctx, MergeJob{Claim: func(ctx context.Context) (ok bool, err error) {
		ok, err = s.claimMerge(ctx, req.ID)
		claimed = claimed || ok
		return ok, err
	}, CIJobs: s.ciJobs(req), ReqID: req.ID, PR: row.Number, Head: row.Head, Call: s.opsCall(req, st),
		LastReviewed: row.LastReviewed, GuardrailApproved: row.GuardrailApproved, Reruns: row.Reruns,
		MarkRerun:      func(ctx context.Context, head string) error { return s.markRerun(ctx, req.ID, head) },
		DeadlinePassed: s.deadlinePassed(st)})
	if res.Open && !claimed { // an earlier request did not merge, and none went out now
		err = errors.Join(err, s.unclaimMerge(ctx, req.ID))
	}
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

// ciJobs are the CI jobs of every verify=ci acceptance item of the requirement (D-296).
func (s *Scheduler) ciJobs(req reqRow) []string {
	ids := make([]string, len(req.Spec.Outcome))
	for i, a := range req.Spec.Outcome {
		ids[i] = a.ID
	}
	return rw.CIJobs(rw.CIItems(req.Spec.Outcome, ids))
}
