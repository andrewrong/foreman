package sched

import (
	"context"
	"database/sql"
	"path/filepath"

	rw "github.com/andrewrong/foreman/internal/pipeline/sched/rows"
	"github.com/andrewrong/foreman/internal/spec/model"
)

// setRunStatus moves a Run between pending and running: running once its
// launch lock is taken, back to pending when a hold kept it from launching
// (D-148). The pid and start time follow once the launcher wrote pid.json.
func (s *Scheduler) setRunStatus(ctx context.Context, runID, from, to string) error {
	return s.d.DB.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `UPDATE runs SET status = ?, running_at = CASE WHEN ? = 'running' THEN ? ELSE running_at END,
			pid = CASE WHEN ? = 'pending' THEN NULL ELSE pid END, pid_start = CASE WHEN ? = 'pending' THEN NULL ELSE pid_start END
			WHERE id = ? AND status = ?`,
			to, to, s.d.Clock.Now().UTC().Format(rw.TimeLayout), to, to, runID, from)
		return err
	})
}

func (s *Scheduler) markRunning(ctx context.Context, runID string) error {
	return s.setRunStatus(ctx, runID, "pending", "running")
}

// endRun closes a Run once its event was applied (PP-3: a Run is ended once;
// the status filter makes a repeat a no-op).
func (s *Scheduler) endRun(ctx context.Context, runID string, ev model.Event) error {
	usage, err := rw.UsageJSON(ev.Usage)
	if err != nil {
		return err
	}
	err = s.d.DB.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `UPDATE runs SET status = 'ended', ended_at = ?, outcome = ?, usage = ?, note = ?, reserved = '[]'
			WHERE id = ? AND status IN ('pending', 'running')`,
			s.d.Clock.Now().UTC().Format(rw.TimeLayout), rw.OutcomeOf(ev.Name), usage, nullIfEmpty(rw.RunNote(ev)), runID)
		return err
	})
	if err == nil {
		s.logRunEnd(runID, ev)
		s.recordUsage(ctx, runID, ev.Usage)
	}
	return err
}

func nullIfEmpty(s string) any {
	if s == "" {
		return nil
	}
	return s
}

// ensureSessionRepo creates the requirement's session repo from the mirror on
// first use (D-045) and records it. A repository released after the merge
// (D-179) is gone: work that comes back creates a new one.
func (s *Scheduler) ensureSessionRepo(ctx context.Context, req reqRow) (string, error) {
	if req.SessionRepo != "" && req.SessionRepoState != "released" {
		return req.SessionRepo, nil
	}
	p, err := s.pjOf(req.ID)
	if err != nil {
		return "", err
	}
	dir := filepath.Join(s.d.Home, "projects", p.Name, "sessions", req.ID)
	repo, err := p.Workspace.CreateSessionRepo(ctx, req.ID, dir)
	if err != nil {
		return "", err
	}
	err = s.d.DB.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `UPDATE requirements SET session_repo = ?, session_repo_state = 'active' WHERE id = ?`, repo, req.ID)
		return err
	})
	return repo, err
}

// savePR upserts the E-PR row (one PR per requirement, D-042).
func (s *Scheduler) savePR(ctx context.Context, req reqRow, number int, head string) error {
	return s.d.DB.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO pull_requests (req_id, number, head_branch, head_sha, state)
			VALUES (?, ?, ?, ?, 'open')
			ON CONFLICT (req_id) DO UPDATE SET number = excluded.number, head_sha = excluded.head_sha,
				state = CASE WHEN state = 'merged' THEN state ELSE 'open' END`, req.ID, number, req.Branch, head)
		return err
	})
}
