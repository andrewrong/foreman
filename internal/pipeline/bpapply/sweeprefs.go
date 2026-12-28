package bpapply

import (
	"context"
	"database/sql"
	"slices"

	"github.com/andrewrong/foreman/internal/store/sqlite"
)

// SweepRefs is the reconciler row "a finished requirement with branches or refs
// left" (D-670): merged and done (mergedDone), or dropped with no Run alive and
// its pull request no longer open (CleanDropped closes that first). At most
// limit requirements per call. tries is the caller's memory between passes: -1
// for one done, else the failed attempts, which puts it behind the untried
// ones. A restart forgets it and looks at every finished requirement again,
// which finds nothing where nothing is left. It reports whether one was swept.
func SweepRefs(ctx context.Context, db *sqlite.DB, cleanerOf func(reqID string) Cleaner, logf func(format string, args ...any), tries map[string]int, limit int) bool {
	type todo struct {
		id      string
		dropped bool
		pr      int
	}
	var list []todo
	err := db.Read(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `SELECT r.id, COALESCE(r.dropped_reason, '') <> '', COALESCE(p.number, 0)
			FROM requirements r LEFT JOIN pull_requests p ON p.req_id = r.id
			WHERE (`+mergedDone+`)
			   OR (COALESCE(r.dropped_reason, '') <> '' AND COALESCE(p.state, '') <> 'open'
			       AND NOT EXISTS (SELECT 1 FROM runs u WHERE u.req_id = r.id AND u.status IN ('pending', 'running', 'killing')))
			ORDER BY r.id`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var t todo
			if err := rows.Scan(&t.id, &t.dropped, &t.pr); err != nil {
				return err
			}
			if tries[t.id] >= 0 {
				list = append(list, t)
			}
		}
		return rows.Err()
	})
	if err != nil {
		logf("sweep of finished requirements: %v", err)
		return false
	}
	slices.SortStableFunc(list, func(a, b todo) int { return tries[a.id] - tries[b.id] })
	did, attempts := false, 0
	for _, t := range list {
		if attempts >= limit {
			break
		}
		c := cleanerOf(t.id)
		if c == nil {
			continue
		}
		attempts++
		if err := c.SweepRefs(ctx, t.id, t.dropped, t.pr); err != nil {
			logf("sweep of %s: %v", t.id, err)
			tries[t.id]++
			continue
		}
		tries[t.id], did = -1, true
	}
	return did
}
