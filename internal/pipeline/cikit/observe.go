package cikit

import (
	"context"
	"database/sql"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/andrewrong/foreman/internal/spec/model"
)

// Observe looks at the first CI result of a requirement (D-192). It is called
// with every l1_pass and l1_fail event; only the first one of each requirement
// counts.
//
//   - A failed job that has no local L0 (no row, a waive, or an uncovered row)
//     is told to the owner at once: L0 could not have caught it.
//   - A failed job that has an l0 or same_as row is recorded; failing the
//     first CI run of two requirements within DriftWindow is told once per
//     window as drift: the local L0 no longer matches CI.
//   - A failed check that matches no job in the workflow files is listed as
//     unknown, never guessed at.
func (k *Kit) Observe(ctx context.Context, s Source, req string, ev model.Event) error {
	if ev.Name != model.EventL1Fail && ev.Name != model.EventL1Pass {
		return nil
	}
	now := k.Clock.Now()
	first := false
	err := k.DB.Write(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO ci_first(project, req, at) VALUES (?, ?, ?)`, s.Project, req, now.UTC().Format(time.RFC3339))
		if err != nil {
			return err
		}
		n, _ := res.RowsAffected()
		first = n > 0
		return nil
	})
	if err != nil || !first || ev.Name != model.EventL1Fail || len(ev.FailedChecks) == 0 {
		return err
	}
	rep, _, err := k.report(ctx, s)
	if err != nil {
		return err
	}
	var noL0, unknown, ambiguous []string
	drifted := map[string]bool{}
	for i, name := range ev.FailedChecks {
		file := ""
		if i < len(ev.FailedWorkflows) {
			file = ev.FailedWorkflows[i]
		}
		job, row, ok, amb := rep.RowFor(name, file)
		switch {
		case amb:
			ambiguous = append(ambiguous, name)
		case !ok:
			unknown = append(unknown, name)
		case row != nil && (len(row.L0) > 0 || len(row.SameAs) > 0):
			drifted[job.Key()] = true
		default:
			noL0 = append(noL0, job.Key())
		}
	}
	if len(noL0) > 0 || len(unknown) > 0 || len(ambiguous) > 0 {
		var b strings.Builder
		fmt.Fprintf(&b, "项目 %s 的需求 %s 首轮 CI 失败。", s.Project, req)
		if len(noL0) > 0 {
			b.WriteString("\n这些检查没有本地 L0，只能在 CI 才发现：" + strings.Join(noL0, "、") + "。补 [[ci]] 的 l0 后下次就会在本地拦住。")
		}
		if len(ambiguous) > 0 {
			b.WriteString("\n这些失败的检查名在多个 workflow 里都有，CI 结果没带 workflow 信息，无法确定是哪一个（不猜）：" + strings.Join(ambiguous, "、") + "。")
		}
		if len(unknown) > 0 {
			b.WriteString("\n这些失败的检查在 workflow 文件里对不上任何 job（未识别，不猜）：" + strings.Join(unknown, "、") + "。")
		}
		if err := k.Notify(ctx, b.String()); err != nil {
			return err
		}
	}
	keys := make([]string, 0, len(drifted))
	for key := range drifted {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		if err := k.drift(ctx, s.Project, key, req, now); err != nil {
			return err
		}
	}
	return nil
}

// drift records one first-run failure of a job that has a local L0 and tells
// the owner when it happened for DriftFailing requirements inside the window,
// once per window.
func (k *Kit) drift(ctx context.Context, project, job, req string, now time.Time) error {
	at := now.UTC().Format(time.RFC3339)
	since := now.Add(-DriftWindow).UTC().Format(time.RFC3339)
	var n int
	send := false
	err := k.DB.Write(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO ci_drift(project, job, req, at) VALUES (?, ?, ?, ?)`, project, job, req, at); err != nil {
			return err
		}
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM ci_drift WHERE project = ? AND job = ? AND at >= ?`, project, job, since).Scan(&n); err != nil {
			return err
		}
		if n < DriftFailing {
			return nil
		}
		var last string
		e := tx.QueryRowContext(ctx, `SELECT at FROM ci_notice WHERE project = ? AND key = ?`, project, "drift:"+job).Scan(&last)
		if e != nil && e != sql.ErrNoRows {
			return e
		}
		if e == nil && last >= since {
			return nil
		}
		send = true
		_, err := tx.ExecContext(ctx, `INSERT INTO ci_notice(project, key, at) VALUES (?, ?, ?)
			ON CONFLICT(project, key) DO UPDATE SET at = excluded.at`, project, "drift:"+job, at)
		return err
	})
	if err != nil || !send {
		return err
	}
	return k.Notify(ctx, fmt.Sprintf("项目 %s：CI 检查 %s 有本地 L0，但 7 天内已有 %d 个需求在首轮 CI 里失败（漂移）：本地 L0 的命令可能和 CI 里跑的不一致，请对照 workflow 修正 [[ci]]。", project, job, n))
}
