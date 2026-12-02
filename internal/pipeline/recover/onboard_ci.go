package recover

import (
	"context"
	"database/sql"
	"time"
)

// ciItem is OB-19 (D-192): every CI check of the default branch has a local
// L0 (l0, same_as or a live waive in [[ci]]). A project that is not yet
// onboarded is not accepted while there are gaps; one that was keeps being
// served and gets a warning, and a failure to read or parse the workflow
// files only warns.
func (o *Onboarding) ciItem(ctx context.Context, t ObTarget) ObResult {
	r := ObResult{ID: "OB-19", Actor: "owner 补 [[ci]]"}
	detail, gaps, err := t.CIGaps(ctx)
	if err != nil {
		r.Status, r.Detail, r.Actor = ObWarn, "无法读取或解析 CI workflow 文件，CI 覆盖未检查（不阻断）："+trunc(err.Error(), 200), "foremand 稍后重试"
		return r
	}
	r.Detail = detail
	switch {
	case gaps == 0:
		r.Status, r.Actor = ObPass, "foremand"
	case o.onboarded(ctx, t.Project):
		r.Status = ObWarn // already served: keep accepting requirements, remind daily
	default:
		r.Status = ObFail // a new project is not accepted with CI gaps
	}
	return r
}

// onboarded: the project passed an onboarding check before OB-19 existed or
// since (a read error counts as not onboarded: the stricter side is retried).
func (o *Onboarding) onboarded(ctx context.Context, project string) bool {
	var n int
	err := o.DB.Read(ctx, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM onboarding_ci WHERE project = ?`, project).Scan(&n)
	})
	return err == nil && n > 0
}

// markOnboarded remembers that project passed a full check.
func (o *Onboarding) markOnboarded(ctx context.Context, project string, at time.Time) error {
	return o.DB.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO onboarding_ci(project, since) VALUES (?, ?)`, project, at.UTC().Format(time.RFC3339))
		return err
	})
}
