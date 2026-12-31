package sched

import (
	"context"
	"database/sql"
	"encoding/json"
	"strings"
	"time"

	"github.com/andrewrong/foreman/internal/pipeline/sched/rows"
)

// prRow is the part of E-PR the reconciler reads.
type prRow struct {
	Number            int
	Head              string
	LastReviewed      string
	GuardrailApproved string
	Reruns            map[string]int // E-PR.l1_reruns: head sha -> count
	// RerunAt is when each head's rerun was requested (E-PR.l1_reruns keys
	// "<head>@at", unix seconds), ReworkedAt the start of the latest check run
	// (D-646).
	RerunAt    map[string]time.Time
	ReworkedAt time.Time
}

// loadPRRow returns the requirement's E-PR row; the zero value if none yet.
func (s *Scheduler) loadPRRow(ctx context.Context, reqID string) (prRow, error) {
	var r prRow
	var n sql.NullInt64
	var head, last, approved, checked sql.NullString
	var reruns string
	err := s.d.DB.Read(ctx, func(tx *sql.Tx) error {
		err := tx.QueryRowContext(ctx, `SELECT number, head_sha, last_reviewed_sha, guardrail_approved_sha, l1_reruns,
			(SELECT MAX(started_at) FROM runs WHERE runs.req_id = pull_requests.req_id AND role = 'check')
			FROM pull_requests WHERE req_id = ?`, reqID).Scan(&n, &head, &last, &approved, &reruns, &checked)
		if err != nil {
			return err
		}
		if approved.String == "" { // a blueprint requirement keeps the owner's grant in its machine (B94)
			err = tx.QueryRowContext(ctx, `SELECT COALESCE(json_extract(bp, '$.guardrail_approved_sha'), '') FROM requirements WHERE id = ?`, reqID).Scan(&approved)
		}
		return err
	})
	if err == sql.ErrNoRows {
		return prRow{Reruns: map[string]int{}}, nil
	}
	if err != nil {
		return r, err
	}
	r = prRow{Number: int(n.Int64), Head: head.String, LastReviewed: last.String, GuardrailApproved: approved.String}
	if err := json.Unmarshal([]byte(reruns), &r.Reruns); err != nil {
		return r, err
	}
	if r.Reruns == nil {
		r.Reruns = map[string]int{}
	}
	r.RerunAt = map[string]time.Time{}
	for k, v := range r.Reruns {
		if head, ok := strings.CutSuffix(k, "@at"); ok {
			r.RerunAt[head] = time.Unix(int64(v), 0).UTC()
		}
	}
	if checked.Valid {
		if r.ReworkedAt, err = time.Parse(rows.TimeLayout, checked.String); err != nil {
			return r, err
		}
	}
	return r, nil
}

// markRerun counts one L1 rerun for a head (at most one per head, ACR-10). It
// is written, with the time, before the rerun is requested.
func (s *Scheduler) markRerun(ctx context.Context, reqID, head string) error {
	return s.d.DB.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `UPDATE pull_requests SET l1_reruns = json_set(l1_reruns, '$."' || ? || '"',
			COALESCE(json_extract(l1_reruns, '$."' || ? || '"'), 0) + 1, '$."' || ? || '@at"', ?) WHERE req_id = ?`,
			head, head, head, s.d.Clock.Now().Unix(), reqID)
		return err
	})
}

// saveHead records the PR head GitHub reports (it changes after update-branch).
func (s *Scheduler) saveHead(ctx context.Context, reqID, head string) error {
	return s.d.DB.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `UPDATE pull_requests SET head_sha = ? WHERE req_id = ?`, head, reqID)
		return err
	})
}

// claimMerge records in bp.merge_sent that the merge request goes out now, and
// refuses it when the requirement has left merging: the owner's late "it is
// real" (Blueprint.RevokeMark) and the merge exclude each other (D-720).
func (s *Scheduler) claimMerge(ctx context.Context, reqID string) (ok bool, err error) {
	err = s.d.DB.Write(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `UPDATE requirements SET bp = json_set(bp, '$.merge_sent', 1) WHERE id = ? AND json_extract(bp, '$.state') = 'merging'`, reqID)
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		ok = n == 1
		return err
	})
	return ok, err
}

// unclaimMerge drops the record: GitHub showed the pull request unmerged after
// the request. A transition drops it too, since it writes bp anew.
func (s *Scheduler) unclaimMerge(ctx context.Context, reqID string) error {
	return s.d.DB.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `UPDATE requirements SET bp = json_remove(bp, '$.merge_sent') WHERE id = ? AND json_extract(bp, '$.merge_sent') IS NOT NULL`, reqID)
		return err
	})
}
