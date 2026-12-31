package bpapply

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/andrewrong/foreman/internal/pipeline/state/blueprint"
	"github.com/andrewrong/foreman/internal/pipeline/state/blueprint/fx"
	"github.com/andrewrong/foreman/internal/spec/model"
)

// The two answers to an allow-mark question (D-709). OptionMarkOK counts from
// the owner's own channels only.
const (
	OptionMarkOK   = "mark_ok"
	OptionMarkReal = "mark_real"
)

// markRealEvent gives the coder the question's lines: the finding that named
// them is replaced by this one.
func markRealEvent(ctx context.Context, tx *sql.Tx, askID string) (blueprint.Event, error) {
	var what string
	err := tx.QueryRowContext(ctx, `SELECT what FROM asks WHERE id = ?`, askID).Scan(&what)
	return blueprint.Event{Name: model.EventOwnerMarkReal, FailingTests: []string{"privguard"},
		LogTail: "The owner says the marked content below is real. Remove it and its allow mark from the files and from every commit of yours that holds it (rewrite them; a later commit that deletes the line does not).\n" + what}, err
}

// Why RevokeMark changed nothing (MarkRevoked.Refused).
const (
	MarkMerged  = "merged"  // the content is on the default branch
	MarkMerging = "merging" // a merge request is out, its answer is not in yet
)

// MarkRevoked is what RevokeMark did.
type MarkRevoked struct {
	Refused string // MarkMerged or MarkMerging: nothing was changed
	State   string // where the requirement is now
	Pushed  bool   // the content went to GitHub since it was let through
}

// RevokeMark is "it is real" on a question already answered with OptionMarkOK
// (D-720). Unless the content is merged it runs withdraw, which takes the
// approval back, and only then sends the requirement back for the removal and
// stops its runs. The write lock is held throughout, so no merge can be claimed
// in between (sched.claimMerge).
func (b *Blueprint) RevokeMark(ctx context.Context, reqID, askID string, withdraw func() error) (out MarkRevoked, err error) {
	err = b.DB.Write(ctx, func(tx *sql.Tx) error {
		m, err := fx.Load(ctx, tx, reqID)
		if err != nil {
			return err
		}
		out.State = m.State
		var merged, sent bool
		err = tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM pull_requests WHERE req_id = r.id AND state = 'merged'), COALESCE(json_extract(r.bp, '$.merge_sent'), 0),
			EXISTS (SELECT 1 FROM runs WHERE req_id = r.id AND role = 'ci_watch' AND started_at >= a.closed_at)
			FROM asks a JOIN requirements r ON r.id = a.req_id WHERE a.id = ? AND r.id = ? AND a.answer = ?`, askID, reqID, OptionMarkOK).Scan(&merged, &sent, &out.Pushed)
		switch {
		case errors.Is(err, sql.ErrNoRows):
			return fmt.Errorf("ask %s of %s has no approval to take back", askID, reqID)
		case err != nil:
			return err
		case merged || m.State == blueprint.Done:
			out.Refused = MarkMerged
			return nil
		case sent:
			out.Refused = MarkMerging
			return nil
		}
		if err := withdraw(); err != nil {
			return err
		}
		if m.State != blueprint.Dropped {
			if out.State, err = b.sendBack(ctx, tx, reqID, askID, m.State); err != nil {
				return err
			}
		}
		_, err = tx.ExecContext(ctx, `UPDATE asks SET answer = ? WHERE id = ?`, OptionMarkReal, askID)
		return err
	})
	return out, err
}

// sendBack moves a requirement whose approval was taken back and returns its
// new state. A question asked meanwhile goes with the state it was about; the
// hand-off's stays.
func (b *Blueprint) sendBack(ctx context.Context, tx *sql.Tx, reqID, askID, from string) (string, error) {
	ev, err := markRealEvent(ctx, tx, askID)
	if err != nil {
		return "", err
	}
	ev.Name = model.EventOwnerMarkRevoked
	if err := killRuns(ctx, tx, reqID); err != nil {
		return "", err
	}
	if from != blueprint.HandedOff {
		if _, err := tx.ExecContext(ctx, `UPDATE asks SET status = 'moot', closed_at = ? WHERE req_id = ? AND status = 'open'`, b.Clock.Now().UTC().Format(TimeLayout), reqID); err != nil {
			return "", err
		}
	}
	out, err := b.applyTx(ctx, tx, reqID, ev)
	return out.To, err
}

// AskMarkAgain closes a question that may not have listed every content and
// has the check, which asks the full one, run again (D-720).
func (b *Blueprint) AskMarkAgain(ctx context.Context, reqID, askID string) error {
	_, err := b.ApplyWith(ctx, reqID, blueprint.Event{Name: model.EventOwnerMarkReask}, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `UPDATE asks SET status = 'moot', closed_at = ? WHERE id = ?`, b.Clock.Now().UTC().Format(TimeLayout), askID)
		return err
	})
	return err
}

// killRuns marks the open runs of a requirement for the reconciler to kill, the
// way kill_run does for a step (D-168).
func killRuns(ctx context.Context, tx *sql.Tx, reqID string) error {
	_, err := tx.ExecContext(ctx, `UPDATE runs SET status = CASE status WHEN 'running' THEN 'killing' ELSE 'killed' END WHERE status IN ('pending', 'running') AND req_id = ?`, reqID)
	return err
}
