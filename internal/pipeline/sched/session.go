package sched

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/andrewrong/foreman/internal/pipeline/recover"
	rw "github.com/andrewrong/foreman/internal/pipeline/sched/rows"
	"github.com/andrewrong/foreman/internal/resource/gate"
	"github.com/andrewrong/foreman/internal/spec/model"
)

// driveSession is the reconciler protocol for running(code|review)
// (state-machine.yaml reconciler): it looks at the run directory, starts the
// session when there is none, leaves a live one alone and ingests a finished
// one. done is false while the session is still starting or running; the
// next Tick looks again. Nothing here blocks on the session.
func (s *Scheduler) driveSession(ctx context.Context, stage SessionStage, job SessionJob) (ev model.Event, done bool, err error) {
	now := s.d.Clock.Now()
	p, err := recover.Inspect(s.d.Procs, job.RunDir, now)
	if err != nil {
		return model.Event{}, false, err
	}
	defer func() {
		if done {
			s.forgetSilent(job.RunID)
		}
	}()
	switch p.Phase {
	case recover.NotStarted:
		if _, err := os.Stat(filepath.Join(job.RunDir, "result.json")); err == nil {
			ev, err := stage.Collect(ctx, job, nil, false) // ended before the lock protocol existed for it
			return ev, err == nil, err
		}
		// D-148 safety net: no lock and no pid means no launch in flight,
		// whatever the Run's status says: held, back to pending; else this
		// start is the retry.
		if why := s.launchHold(ctx, job.StepID); why != "" {
			s.noteCause("", job.StepID, "pause", why)
			return model.Event{}, false, s.setRunStatus(ctx, job.RunID, "running", "pending")
		}
		return s.startSession(ctx, stage, job, 1)
	case recover.Starting:
		return model.Event{}, false, nil
	case recover.StartFailed:
		if p.Attempt >= recover.MaxStartAttempts {
			return startFailedEvent(job.RunDir), true, nil
		}
		if err := recover.DropLock(s.d.Procs, job.RunDir); err != nil {
			return model.Event{}, false, err
		}
		return s.startSession(ctx, stage, job, p.Attempt+1)
	case recover.Alive:
		return s.watchSession(ctx, stage, job, p, now)
	}
	return s.collectExited(ctx, stage, job, p)
}

// watchSession leaves a live session alone until its timeout, then kills it
// and ingests what it left.
func (s *Scheduler) watchSession(ctx context.Context, stage SessionStage, job SessionJob, p recover.Probe, now time.Time) (model.Event, bool, error) {
	if err := s.recordPid(ctx, job.RunID, p.Pid); err != nil {
		return model.Event{}, false, err
	}
	s.rewatch(job, p.Pid.Pid)
	s.observeWindows(job, false)
	if s.delivered(job, now) { // D-689: the result is in; only leftovers keep it up
		s.logf("run %s of %s delivered its result and did not exit: ending it", job.RunID, job.StepID)
		return s.collectExited(ctx, stage, job, p)
	}
	if last, silent := s.silent(job, now); silent { // D-141 2
		return s.endSilent(ctx, stage, job, last)
	}
	if p.Since.IsZero() || now.Sub(p.Since) < stage.Timeout() {
		return model.Event{}, false, nil
	}
	if _, err := s.d.Procs.KillRun(job.RunDir); err != nil {
		return model.Event{}, false, err
	}
	ev, err := stage.Collect(ctx, job, nil, true)
	return ev, err == nil, err
}

// rewatch puts the CPU watchdog back on a live session this process did not
// start, once per run (D-680).
func (s *Scheduler) rewatch(job SessionJob, pid int) {
	w, ok := s.d.Procs.(interface{ Watch(runDir string, pid int) })
	s.mu.Lock()
	adopted := s.procs[job.RunID] == nil && !s.watched[job.RunID]
	if adopted {
		if s.watched == nil {
			s.watched = map[string]bool{}
		}
		s.watched[job.RunID] = true
	}
	s.mu.Unlock()
	if ok && adopted {
		w.Watch(job.RunDir, pid)
	}
}

// collectExited: the process is gone (or its pid was recycled). Sweep strays
// that escaped the session group, then ingest result.json or report infra.
func (s *Scheduler) collectExited(ctx context.Context, stage SessionStage, job SessionJob, p recover.Probe) (model.Event, bool, error) {
	if err := s.recordPid(ctx, job.RunID, p.Pid); err != nil {
		return model.Event{}, false, err
	}
	if _, err := s.d.Procs.KillRun(job.RunDir); err != nil {
		return model.Event{}, false, err
	}
	s.observeWindows(job, true)
	var exited Proc
	if h := s.takeProc(job.RunID); h != nil {
		<-h.Done() // already exited: waiting only lets the reaper finish
		exited = h
	}
	if paused, err := s.pauseOnQuota(ctx, job); paused || err != nil { // D-173
		return model.Event{}, false, err
	}
	if paused, err := s.pauseOnVolume(ctx, job); paused || err != nil { // D-542
		return model.Event{}, false, err
	}
	if again, err := s.rerunAfterAPIError(ctx, stage, job); again || err != nil { // D-141 3
		return model.Event{}, false, err
	}
	ev, err := stage.Collect(ctx, job, exited, false)
	if err != nil {
		err = fmt.Errorf("%w: %w", errCollect, err)
	}
	return ev, err == nil, err
}

// errCollect marks an error of reading a finished session's result (D-151).
var errCollect = errors.New("collect the session result")

// startSession takes launch.lock (O_EXCL), starts the session through the
// stage and, once pid.json exists, records the pid in the Run.
func (s *Scheduler) startSession(ctx context.Context, stage SessionStage, job SessionJob, attempt int) (model.Event, bool, error) {
	if s.launchHold(ctx, job.StepID) != "" { // D-110 1, D-210: no new session while held; the Run stays pending
		return model.Event{}, false, nil
	}
	h, err := stage.Start(ctx, job, func() error {
		return recover.TakeLock(job.RunDir, s.d.Clock.Now(), attempt)
	})
	if err != nil {
		// A launch that failed after the lock was taken keeps its lock: after
		// StartGrace the next Tick sees StartFailed, retries once and then
		// reports infra (state-machine.yaml reconciler). Dropping it here made a
		// launch that always fails retry forever with the Run left running.
		if errors.Is(err, recover.ErrLockExists) {
			return model.Event{}, false, nil // another start is in flight
		}
		return model.Event{}, false, err
	}
	s.mu.Lock()
	s.procs[job.RunID] = h
	s.mu.Unlock()
	s.noteCause("", job.StepID, "pause", "")
	pf, ok, err := s.d.Procs.ReadPid(job.RunDir)
	if err != nil || !ok {
		return model.Event{}, false, err
	}
	return model.Event{}, false, s.recordPid(ctx, job.RunID, pf)
}

func (s *Scheduler) takeProc(runID string) Proc {
	s.mu.Lock()
	defer s.mu.Unlock()
	h := s.procs[runID]
	delete(s.procs, runID)
	return h
}

// WaitSessions blocks until every session this Scheduler started has exited.
// Tests use it to wait for a real process exit between Ticks without sleeping;
// a restarted daemon has no handle on sessions its predecessor started and
// relies on pid.json probing instead.
func (s *Scheduler) WaitSessions() {
	s.mu.Lock()
	hs := make([]Proc, 0, len(s.procs))
	for _, h := range s.procs {
		hs = append(hs, h)
	}
	s.mu.Unlock()
	for _, h := range hs {
		<-h.Done()
	}
}

// recordPid stores the session's pid and start time in the Run (again after a
// relaunch, a no-op while they are unchanged); the launcher wrote them to
// pid.json before exec (reconciler: only then does foremand put the pid in
// the Run). It is also what makes a pending Run running (D-148): the status
// follows the confirmed launch, and work.db refuses running without a pid.
func (s *Scheduler) recordPid(ctx context.Context, runID string, pf recover.PidFile) error {
	return s.d.DB.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `UPDATE runs SET pid = ?, pid_start = ?, status = CASE status WHEN 'pending' THEN 'running' ELSE status END,
			running_at = CASE WHEN status = 'pending' THEN ? ELSE running_at END
			WHERE id = ? AND (pid IS NOT ? OR pid_start IS NOT ? OR status = 'pending')`,
			pf.Pid, pf.StartTime, s.d.Clock.Now().UTC().Format(rw.TimeLayout), runID, pf.Pid, pf.StartTime)
		return err
	})
}

// holdRun keeps the lease of a step's current Run and persists its items in
// runs.reserved, from which a restarted foremand rebuilds the ledger (RT-5).
func (s *Scheduler) holdRun(ctx context.Context, stepID string, l *gate.Lease) error {
	s.hold(stepID, l)
	run, ok, err := s.currentRun(ctx, stepID)
	if err != nil || !ok {
		return err
	}
	return s.d.DB.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `UPDATE runs SET reserved = ? WHERE id = ?`, recover.ReservedJSON(l.Items()), run.ID)
		return err
	})
}

// AdoptLeases hands over the leases recover.Startup re-adopted, by step id.
func (s *Scheduler) AdoptLeases(leases map[string]*gate.Lease) {
	for id, l := range leases {
		s.hold(id, l)
	}
}

// startFailedEvent is the infra event of a session that did not start twice:
// the launcher's own error is in the run's stderr.log, so its redacted tail goes
// into the run record, with the failure class when the tail names one (D-200;
// a launch that failed is the environment's, never the step's).
func startFailedEvent(runDir string) model.Event {
	ev := model.Event{Name: model.EventInfra, Detail: "session failed to start twice"}
	tail, from, kind := model.SessionTail(runDir)
	if kind != "" {
		ev.Detail += " (" + string(kind) + ")"
	}
	ev.Note = ev.Detail
	if tail != "" {
		ev.Note += " | " + from + " tail: " + recover.Redact(tail)
	}
	return ev
}

// scarce reports whether the model quota is scarce now (D-210).
func (s *Scheduler) scarce() bool { return s.d.Scarce != nil && s.d.Scarce() }

// launchHold says why a session of stepID may not be started now: "halt" while
// the breaker or a usage-limit pause is open (D-110), "quota-scarce" for a
// step below P1 while the quota is scarce (D-210), else "".
func (s *Scheduler) launchHold(ctx context.Context, stepID string) string {
	if s.halted() {
		return "halt"
	}
	if !s.scarce() {
		return ""
	}
	st, err := s.loadStep(ctx, stepID)
	if err != nil {
		return "" // not a step row (a blueprint pseudo step): D-110 alone holds it
	}
	req, err := s.loadReq(ctx, st.ReqID)
	if err != nil {
		return ""
	}
	if s.effLevel(req.ID, req.Priority, st.QueuedAt) > 1 {
		return "quota-scarce"
	}
	return ""
}
