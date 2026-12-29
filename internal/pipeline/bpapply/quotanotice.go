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
// while the outage lasts. quotaPeriod ends an outage no verdict ended: the
// quota resets monthly.
const (
	quotaNotice = "outcome_ci_quota"
	quotaPeriod = 32 * 24 * time.Hour
)

// queueQuotaNotice tells the owner once per project and outage, however many
// requirements wait. The chat pump holds it over the quiet hours.
func queueQuotaNotice(ctx context.Context, tx *sql.Tx, reqID, now string) error {
	at, err := time.Parse(TimeLayout, now)
	if err != nil {
		return err
	}
	project := model.ProjectOf(reqID)
	msg := fmt.Sprintf("项目 %s：GitHub Actions 的免费额度用完了（或达到消费上限），CI 任务没有启动。\n相关需求会等着，每月重置后自动继续，不需要改代码。\n你需要做什么：无需操作；想提前恢复，可以到 GitHub 的 Billing 页面处理付款或消费上限。", project)
	_, err = tx.ExecContext(ctx, `INSERT INTO notify_queue (kind, req_id, subject, message, created_at)
		SELECT ?, NULL, ?, ?, ? WHERE NOT EXISTS (SELECT 1 FROM notify_queue WHERE kind = ? AND subject = ? AND created_at > ?)`,
		quotaNotice, project, msg, now, quotaNotice, project, at.Add(-quotaPeriod).Format(TimeLayout))
	return err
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
