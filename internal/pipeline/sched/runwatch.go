package sched

import (
	"cmp"
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/andrewrong/foreman/internal/pipeline/recover"
	"github.com/andrewrong/foreman/internal/spec/model"
)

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
	return cmp.Or(rec.act.Last, "its start"), true
}

// deliveredGrace is how long a session that delivered its result may still take
// to start another turn or rewrite the file before it is ended (D-689).
const deliveredGrace = time.Minute

// deliveredRec is what the scheduler last saw of a session's result and stream.
type deliveredRec struct {
	result, stream string    // stamps of result.json and stdout.log
	since          time.Time // when this result was first seen delivered; zero: it is not
}

// delivered reports whether the live session of job has had its result
// delivered for the whole grace (D-689): only coder and reviewer results are
// checked, and only a process still up this long after its last turn is one
// waiting for leftover background commands.
func (s *Scheduler) delivered(job SessionJob, now time.Time) bool {
	w := s.d.Watch
	if w.Delivered == nil || (job.Role != RoleCoder && job.Role != RoleReviewer) {
		return false
	}
	stamp := func(name string) string {
		fi, err := os.Stat(filepath.Join(job.RunDir, name))
		if err != nil {
			return ""
		}
		return fmt.Sprint(fi.Size(), fi.ModTime().UnixNano())
	}
	result, stream := stamp("result.json"), stamp("stdout.log")
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.deliveredRecs == nil {
		s.deliveredRecs = map[string]deliveredRec{}
	}
	rec := s.deliveredRecs[job.RunID]
	if result != rec.result {
		rec = deliveredRec{result: result}
	} else if stream == rec.stream {
		return !rec.since.IsZero() && now.Sub(rec.since) >= deliveredGrace
	}
	rec.stream = stream
	switch {
	case result == "" || !w.Delivered(job):
		rec.since = time.Time{}
	case rec.since.IsZero():
		rec.since = now
	}
	s.deliveredRecs[job.RunID] = rec
	return !rec.since.IsZero() && now.Sub(rec.since) >= deliveredGrace
}

// observeWindows hands the stream of job to the quota observer (D-515): when
// stdout.log has grown since the last look, or always when final (the session
// has ended, so the next look would never come).
func (s *Scheduler) observeWindows(job SessionJob, final bool) {
	w := s.d.Watch.Windows
	if w == nil {
		return
	}
	fi, err := os.Stat(filepath.Join(job.RunDir, "stdout.log"))
	if err != nil {
		return
	}
	s.mu.Lock()
	if s.quotaSeen == nil {
		s.quotaSeen = map[string]int64{}
	}
	last, seen := s.quotaSeen[job.RunID]
	if final {
		delete(s.quotaSeen, job.RunID) // the run's session is over: nothing more to track
	} else {
		s.quotaSeen[job.RunID] = fi.Size()
	}
	s.mu.Unlock()
	if final || !seen || last != fi.Size() {
		w(job.RunDir)
	}
}

func (s *Scheduler) forgetSilent(runID string) {
	s.mu.Lock()
	delete(s.silentRecs, runID)
	delete(s.deliveredRecs, runID)
	delete(s.watched, runID)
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
		ev.Detail = SilentNotePrefix + recover.Redact(last)
		if job.Role == RoleCoder || job.Role == RoleReviewer {
			ev.Name = model.EventSessionSilent
		}
		s.logf("run %s of %s went silent: %s", job.RunID, job.StepID, ev.Detail)
	}
	return ev, true, nil
}

// rerunAfterAPIError starts the session of an ended Run once more when it
// left no output and its final result was a retryable API error (D-141 3).
// The logs of the first launch are kept next to the new ones. It reports
// whether it relaunched.
func (s *Scheduler) rerunAfterAPIError(ctx context.Context, stage SessionStage, job SessionJob) (bool, error) {
	w := s.d.Watch
	if w.RetryableEnd == nil || !recover.APIRerunDue(job.RunDir) {
		return false, nil
	}
	reason, ok := w.RetryableEnd(job.RunDir)
	if !ok {
		return false, nil
	}
	if err := recover.PrepareAPIRerun(s.d.Procs, job.RunDir); err != nil {
		return false, err
	}
	s.logf("run %s of %s ended on a retryable API error, starting it again: %s", job.RunID, job.StepID, recover.Redact(reason))
	_, _, err := s.startSession(ctx, stage, job, 1)
	return true, err
}

// pauseOnQuota is the outcome class of a session that ended on the usage limit
// of the model subscription (D-173): no event, so no infra count and no hold.
// The pause is global (QuotaHit), and the Run goes back to pending with its
// logs aside, to start afresh once dispatch resumes. It reports whether it did.
func (s *Scheduler) pauseOnQuota(ctx context.Context, job SessionJob) (bool, error) {
	w := s.d.Watch
	if w.QuotaEnd == nil || !recover.NoOutput(job.RunDir) {
		return false, nil
	}
	resetAt, ok := w.QuotaEnd(job.RunDir, s.d.Clock.Now())
	if !ok {
		return false, nil
	}
	if w.QuotaHit != nil {
		w.QuotaHit(ctx, resetAt)
	}
	why := quotaSummary(job.RunDir, resetAt)
	if err := recover.PrepareQuotaPause(s.d.Procs, job.RunDir); err != nil {
		return false, err
	}
	s.forgetSilent(job.RunID)
	s.noteCause("", job.StepID, "pause", "quota")
	s.logf("run %s of %s hit the model usage limit (%s): dispatch is paused, the Run starts again after the reset", job.RunID, job.StepID, why)
	// D-277: the Run stays open, but its note says why it waits.
	if err := s.d.DB.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `UPDATE runs SET note = ? WHERE id = ?`, "quota: "+why, job.RunID)
		return err
	}); err != nil {
		return false, err
	}
	return true, s.setRunStatus(ctx, job.RunID, "running", "pending")
}

// volumeRequeueMax bounds how often one Run is put back for a denied volume
// (D-542 4): a flapping volume ends in the ordinary infra path, which has its
// own cap and hand-off, instead of looping.
const volumeRequeueMax = 3

// pauseOnVolume puts a Run back to pending when its session ended with no
// output because the OS denied foreman the volume (D-542 1). The step is not at
// fault: no event is applied, so neither an infra count nor a coder attempt is
// spent. Dispatch is held by the volume monitor until access is back.
func (s *Scheduler) pauseOnVolume(ctx context.Context, job SessionJob) (bool, error) {
	w := s.d.Watch
	if w.VolumeEnd == nil || !recover.NoOutput(job.RunDir) || recover.VolumeRequeues(job.RunDir) >= volumeRequeueMax {
		return false, nil
	}
	why, ok := w.VolumeEnd(ctx, job.RunDir)
	if !ok {
		return false, nil
	}
	return true, s.requeueForVolume(ctx, job.RunID, job.StepID, job.RunDir, why)
}

// requeueForVolume is the one way a Run goes back to pending for a denied
// volume, whatever stage it ran: the requeue is counted in its run directory,
// its logs are kept aside, the note says why. No event is applied.
func (s *Scheduler) requeueForVolume(ctx context.Context, runID, stepID, runDir, why string) error {
	if err := os.MkdirAll(runDir, 0o700); err != nil {
		return err
	}
	if err := recover.PrepareVolumePause(s.d.Procs, runDir); err != nil {
		return err
	}
	s.forgetSilent(runID)
	s.noteCause("", stepID, "pause", "volume")
	s.logf("run %s of %s ended because the volume was denied (%s): the Run starts again once access is back", runID, stepID, why)
	if err := s.d.DB.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `UPDATE runs SET note = ? WHERE id = ?`, "volume: "+why, runID)
		return err
	}); err != nil {
		return err
	}
	return s.setRunStatus(ctx, runID, "running", "pending")
}

// quotaSummary is the CLI's last output line (redacted, at most 500 bytes) and
// the reset time when it has one: the reason a quota pause records (D-277).
func quotaSummary(runDir string, resetAt time.Time) string {
	tail, _, _ := model.SessionTail(runDir)
	last := tail
	if i := strings.LastIndex(tail, "\n"); i >= 0 {
		last = tail[i+1:]
	}
	last = recover.Redact(strings.TrimSpace(last))
	if len(last) > 500 {
		last = strings.ToValidUTF8(last[:500], "")
	}
	if !resetAt.IsZero() {
		last += " | reset at " + resetAt.UTC().Format(time.RFC3339)
	}
	return last
}
