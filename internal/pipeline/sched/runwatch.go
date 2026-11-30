package sched

import (
	"context"
	"os"
	"path/filepath"
	"time"

	"github.com/andrewrong/foreman/internal/pipeline/recover"
	"github.com/andrewrong/foreman/internal/pipeline/state"
	"github.com/andrewrong/foreman/internal/spec/model"
)

// The Run lifecycle (D-141): foreman answers for every session it starts. A
// session that never starts is handled by the launch lock (recover.StartGrace),
// one that goes silent is ended and started again here, one that ends on a
// retryable API error is started once more, and failures that several Runs
// share are reported to the owner.

// RunWatch configures the Run lifecycle. The zero value switches all of it
// off: no silence detection, no API-error rerun, no failure report, no kept
// streams.
type RunWatch struct {
	// SilentAfter is how long stdout.log may stay unchanged; zero disables
	// silence detection. BashGrace is added to the timeout of a pending Bash
	// call, which may legitimately keep the stream quiet for that long.
	SilentAfter, BashGrace time.Duration
	// Activity reads what a live session's stream shows (the harness adapter).
	Activity func(runDir string) (model.Activity, error)
	// RetryableEnd says whether a session that left no result ended on a
	// retryable API error (the harness adapter); reason is the error line.
	RetryableEnd func(runDir string) (reason string, ok bool)
	// KeepOK is how many streams of Runs that ended well are kept (D-141 5).
	KeepOK int
	// Failed, if set, is told about every Run that failed or could not be
	// started, to find failures the Runs share (D-141 4).
	Failed func(ctx context.Context, f RunFailure)
}

// RunFailure is one failed Run: Signature is the failure signature of D-138
// and Detail the error text it was made from.
type RunFailure struct {
	RunID, StepID, Role, Signature, Detail string
	At                                     time.Time
}

// SilentNotePrefix starts the note of a Run that was ended for going silent;
// the next Run of the step is told the rest (Brief.Hint).
const SilentNotePrefix = "previous attempt went silent after "

// silentRec is what the scheduler has seen of one live session's stream.
type silentRec struct {
	size   int64     // size of stdout.log when last looked at
	at     time.Time // when that size was first seen
	act    model.Activity
	haveAt bool // act describes the stream at size
}

// silentLimit is how long a session whose stream shows act may stay silent.
func silentLimit(w RunWatch, act model.Activity) time.Duration {
	limit := w.SilentAfter
	if act.PendingBashTimeout > 0 {
		limit = max(limit, act.PendingBashTimeout+w.BashGrace)
	}
	return limit
}

// silent reports whether the live session of job has been silent past its
// limit, and what its last event was. The clock is the scheduler's: stdout.log
// is looked at once per Tick and the time its size last changed is
// remembered (not the file's mtime). A scheduler that has just started sees a
// session for the first time and counts from now.
func (s *Scheduler) silent(job SessionJob, now time.Time) (last string, silent bool) {
	w := s.d.Watch
	if w.SilentAfter <= 0 || w.Activity == nil {
		return "", false
	}
	var size int64
	if fi, err := os.Stat(filepath.Join(job.RunDir, "stdout.log")); err == nil {
		size = fi.Size()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.silentRecs == nil {
		s.silentRecs = map[string]*silentRec{}
	}
	rec := s.silentRecs[job.RunID]
	if rec == nil || rec.size != size {
		s.silentRecs[job.RunID] = &silentRec{size: size, at: now}
		return "", false
	}
	if now.Sub(rec.at) < w.SilentAfter {
		return "", false
	}
	if !rec.haveAt { // read the stream once per size, not once per Tick
		rec.act, _ = w.Activity(job.RunDir)
		rec.haveAt = true
	}
	since := rec.at
	if t := rec.act.LastEventAt; t.After(since) && !t.After(now) {
		since = t // the stream's own clock, when it is later than what was seen
	}
	if now.Sub(since) < silentLimit(w, rec.act) {
		return "", false
	}
	return rec.act.Last, true
}

func (s *Scheduler) forgetSilent(runID string) {
	s.mu.Lock()
	delete(s.silentRecs, runID)
	s.mu.Unlock()
}

// endSilent ends a session that went silent: it kills the process group and
// ingests what the session left. A result file outranks the silence; without
// one, a coder or reviewer Run reports session_silent (S84, S85) and any other
// role the timeout it already has.
func (s *Scheduler) endSilent(ctx context.Context, stage SessionStage, job SessionJob, last string) (model.Event, bool, error) {
	if _, err := s.d.Procs.KillRun(job.RunDir); err != nil {
		return model.Event{}, false, err
	}
	s.takeProc(job.RunID) // killed: its reaper finishes on its own
	ev, err := stage.Collect(ctx, job, nil, true)
	if err != nil {
		return ev, false, err
	}
	if ev.Name == model.EventInfra {
		ev.Detail = SilentNotePrefix + state.Redact(orUnknown(last))
		if job.Role == RoleCoder || job.Role == RoleReviewer {
			ev.Name = model.EventSessionSilent
		}
		s.logf("run %s of %s went silent: %s", job.RunID, job.StepID, ev.Detail)
	}
	return ev, true, nil
}

func orUnknown(s string) string {
	if s == "" {
		return "its start"
	}
	return s
}

// outputFiles are the files a session of any role leaves its result in.
func outputFiles() []string { return []string{"result.json", "plan.json", "draft.json"} }

// rerunAfterAPIError starts the session of an ended Run once more when it
// left no output and its final result was a retryable API error (D-141 3).
// The logs of the first launch are kept next to the new ones. It reports
// whether it relaunched.
func (s *Scheduler) rerunAfterAPIError(ctx context.Context, stage SessionStage, job SessionJob) (bool, error) {
	w := s.d.Watch
	if w.RetryableEnd == nil || recover.APIReruns(job.RunDir) > 0 {
		return false, nil
	}
	for _, f := range outputFiles() {
		if _, err := os.Stat(filepath.Join(job.RunDir, f)); err == nil {
			return false, nil
		}
	}
	reason, ok := w.RetryableEnd(job.RunDir)
	if !ok {
		return false, nil
	}
	if err := recover.PrepareAPIRerun(s.d.Procs, job.RunDir); err != nil {
		return false, err
	}
	s.logf("run %s of %s ended on a retryable API error, starting it again: %s", job.RunID, job.StepID, state.Redact(reason))
	_, _, err := s.startSession(ctx, stage, job, 1)
	return true, err
}

// runFailed tells Watch.Failed about a Run that failed. The signature is the
// failure signature of D-138: the failing check (or the event) and the first
// failure reason of the text.
func (s *Scheduler) runFailed(ctx context.Context, job SessionJob, event string, tests []string, text string) {
	if s.d.Watch.Failed == nil {
		return
	}
	if len(tests) == 0 {
		tests = []string{event}
	}
	s.d.Watch.Failed(ctx, RunFailure{RunID: job.RunID, StepID: job.StepID, Role: job.Role,
		Signature: state.FailureSignature(tests, state.Redact(text)), Detail: state.Redact(text), At: s.d.Clock.Now()})
}

// failedEvent reports the Run that ended with ev when that is a failure of
// the system or the project rather than a verdict on the work (D-141 4).
func (s *Scheduler) failedEvent(ctx context.Context, run runRow, st stepRow, ev model.Event) {
	job := SessionJob{RunID: run.ID, StepID: st.ID, Role: stageRole(st.Type, st.Stage)}
	switch ev.Name {
	case model.EventInfra, model.EventBadResult, model.EventSessionSilent:
		s.runFailed(ctx, job, ev.Name, nil, ev.Detail)
	case model.EventCheckFail, model.EventL1Fail:
		s.runFailed(ctx, job, ev.Name, ev.FailingTests, ev.LogTail)
	}
}
