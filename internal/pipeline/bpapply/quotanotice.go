package bpapply

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	"github.com/andrewrong/foreman/internal/pipeline/state/blueprint"
	"github.com/andrewrong/foreman/internal/spec/model"
)

// quotaNotice is the queue kind of the D-684 notice; its subject is the project
// while the outage lasts. The cause is a guess, so the notice is repeated every
// quotaRepeat while waiting. A requirement waiting on the quota asks again
// within quotaSpacing, so a longer silence than quotaGone means an outage that
// ended without a CI verdict.
const (
	quotaNotice = "outcome_ci_quota"
	quotaRepeat = 24 * time.Hour
	quotaGone   = 48 * time.Hour
)

// queueQuotaNotice tells the owner about a waiting project at most once a day,
// however many requirements wait. The chat pump holds it over the quiet hours.
func queueQuotaNotice(ctx context.Context, tx *sql.Tx, reqID, now string) error {
	at, err := time.Parse(TimeLayout, now)
	if err != nil {
		return err
	}
	project := model.ProjectOf(reqID)
	if _, err := tx.ExecContext(ctx, `UPDATE notify_queue SET subject = ? WHERE kind = ? AND subject = ?
		AND (SELECT MAX(created_at) FROM notify_queue WHERE kind = ? AND subject = ?) <= ?`,
		project+"/ended", quotaNotice, project, quotaNotice, project, at.Add(-quotaGone).Format(TimeLayout)); err != nil {
		return err
	}
	msg := fmt.Sprintf("项目 %s：GitHub 没有分配机器，很可能是免费额度用完或账单问题；代码没有问题的迹象。\nforeman 会等待并自动重试，不会因此改代码；请在 GitHub 的 Billing 页面确认。\n想马上重试：foreman continue %s", project, reqID)
	_, err = tx.ExecContext(ctx, `INSERT INTO notify_queue (kind, req_id, subject, message, created_at)
		SELECT ?, NULL, ?, ?, ? WHERE NOT EXISTS (SELECT 1 FROM notify_queue WHERE kind = ? AND subject = ? AND created_at > ?)`,
		quotaNotice, project, msg, now, quotaNotice, project, at.Add(-quotaRepeat).Format(TimeLayout))
	return err
}

// QuotaWaitSince is when the running outage of the requirement's project was
// first told; zero when there is none.
func QuotaWaitSince(ctx context.Context, tx *sql.Tx, reqID string) (time.Time, error) {
	var first sql.NullString
	err := tx.QueryRowContext(ctx, `SELECT MIN(created_at) FROM notify_queue WHERE kind = ? AND subject = ?`,
		quotaNotice, model.ProjectOf(reqID)).Scan(&first)
	if err != nil || !first.Valid {
		return time.Time{}, err
	}
	return time.Parse(TimeLayout, first.String)
}

// endQuotaOutage: a CI verdict of the project shows its jobs run again, so the
// next outage is told anew.
func endQuotaOutage(ctx context.Context, tx *sql.Tx, reqID string, ev blueprint.Event) error {
	if ev.Name != "ci_pass" && (ev.Name != "ci_fail" || ev.CIQuota) {
		return nil
	}
	project := model.ProjectOf(reqID)
	_, err := tx.ExecContext(ctx, `UPDATE notify_queue SET subject = ? WHERE kind = ? AND subject = ?`,
		project+"/ended", quotaNotice, project)
	return err
}

// forceQuotaRerun dates the head's last quota rerun to the epoch: the next CI
// read reruns the failed jobs at once (owner's continue, D-684 6).
func forceQuotaRerun(ctx context.Context, tx *sql.Tx, reqID string) error {
	_, err := tx.ExecContext(ctx, `UPDATE pull_requests SET l1_reruns = json_set(l1_reruns, '$."' || head_sha || '#quota@at"', 0) WHERE req_id = ?`, reqID)
	return err
}
