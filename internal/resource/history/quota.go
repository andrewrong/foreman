package history

import (
	"context"
	"database/sql"
	"time"

	"github.com/andrewrong/foreman/internal/resource/meter"
	"github.com/andrewrong/foreman/internal/store/sqlite"
)

// Quota persists the latest model quota windows in work.db model_quota
// (D-515), so a restart or deploy does not blank the home page's quota cards
// or the gate's view of the model windows.
type Quota struct{ db *sqlite.DB }

// NewQuota returns a Quota over work.db.
func NewQuota(db *sqlite.DB) *Quota { return &Quota{db: db} }

// Save upserts one window. An older measurement never replaces a newer row.
func (q *Quota) Save(ctx context.Context, w meter.ModelWindow) error {
	return q.db.Write(ctx, func(tx *sql.Tx) error {
		var resets int64
		if !w.ResetsAt.IsZero() {
			resets = w.ResetsAt.Unix()
		}
		_, err := tx.Exec(`INSERT INTO model_quota(resource, harness, account, window, used_pct, resets_at, measured_at,
status, overage_status, overage_reason, using_overage, source) VALUES (?,?,?,?,?,?,?,?,?,?,?,?)
ON CONFLICT(resource) DO UPDATE SET used_pct=excluded.used_pct, resets_at=excluded.resets_at,
measured_at=excluded.measured_at, status=excluded.status, overage_status=excluded.overage_status,
overage_reason=excluded.overage_reason, using_overage=excluded.using_overage, source=excluded.source
WHERE excluded.resets_at > model_quota.resets_at
  OR (excluded.resets_at = model_quota.resets_at AND excluded.measured_at >= model_quota.measured_at)`,
			w.Resource(), w.Harness, w.Account, w.Window, w.UsedPct, resets, w.MeasuredAt.Unix(),
			w.Status, w.OverageStatus, w.OverageReason, w.UsingOverage, w.Source)
		return err
	})
}

// Load returns every saved window, sorted by resource.
func (q *Quota) Load(ctx context.Context) ([]meter.ModelWindow, error) {
	var out []meter.ModelWindow
	err := q.db.Read(ctx, func(tx *sql.Tx) error {
		rows, err := tx.Query(`SELECT harness, account, window, used_pct, resets_at, measured_at, status,
overage_status, overage_reason, using_overage, source FROM model_quota ORDER BY resource`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var w meter.ModelWindow
			var resets, measured int64
			if err := rows.Scan(&w.Harness, &w.Account, &w.Window, &w.UsedPct, &resets, &measured, &w.Status,
				&w.OverageStatus, &w.OverageReason, &w.UsingOverage, &w.Source); err != nil {
				return err
			}
			if resets > 0 {
				w.ResetsAt = time.Unix(resets, 0)
			}
			w.MeasuredAt = time.Unix(measured, 0)
			out = append(out, w)
		}
		return rows.Err()
	})
	return out, err
}
