package bpapply

import (
	"context"
	"database/sql"

	"github.com/andrewrong/foreman/internal/store/sqlite"
)

// mergedDone holds for a requirement r whose pull requests are all merged and
// that the state machine will do nothing more with (CleanMerged, SweepRefs).
const mergedDone = `COALESCE(r.dropped_reason, '') = '' AND ((r.flow = 'legacy' AND r.status = 'submitted') OR (r.flow = 'blueprint' AND json_extract(r.bp, '$.state') = 'done')) AND r.hold = 'none' AND r.pending_run = 'none'
  AND EXISTS (SELECT 1 FROM pull_requests p WHERE p.req_id = r.id)
  AND NOT EXISTS (SELECT 1 FROM pull_requests p WHERE p.req_id = r.id AND p.state <> 'merged')
  AND NOT EXISTS (SELECT 1 FROM steps s WHERE s.req_id = r.id AND s.state NOT IN ('done', 'dropped'))
  AND NOT EXISTS (SELECT 1 FROM runs u WHERE u.req_id = r.id AND u.status IN ('pending', 'running', 'killing'))`

// CleanMerged is the reconciler row "all pull requests merged and a session
// repository left" (D-179): delete the session repository of a merged
// requirement and mark it released. Nothing after the merge reads the
// directory: deployment builds from the mirror (keeper), the report reads the
// database, and the derived phase of a merged requirement (reporting, done) is
// ahead of building and integrating. The repository is kept while anything the
// state machine could still do needs it: a Run of the requirement that has not
// ended (as CleanDropped defines), a step that is not done or dropped, a
// pending planner Run, or a hold. A blueprint requirement is merged when its machine is done (B70: its status
// stays draft). A dropped requirement is
// CleanDropped's. At most limit repositories are deleted per call so that the
// first pass after a deployment does not stall the loop; the rest follow on
// the next passes. Failures are logged, never returned, and do not count
// against limit; the done marker (session_repo_state=released) is written only
// after the delete succeeded, so a failed one is tried again. It reports
// whether one was deleted. Only the Cleaner touches the disk.
func CleanMerged(ctx context.Context, db *sqlite.DB, cleanerOf func(reqID string) Cleaner, logf func(format string, args ...any), limit int) bool {
	type todo struct{ id, repo string }
	var list []todo
	err := db.Read(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `SELECT r.id, r.session_repo FROM requirements r
			WHERE COALESCE(r.session_repo, '') <> '' AND r.session_repo_state IN ('active', 'releasing')
			  AND `+mergedDone+`
			ORDER BY r.id`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var t todo
			if err := rows.Scan(&t.id, &t.repo); err != nil {
				return err
			}
			list = append(list, t)
		}
		return rows.Err()
	})
	if err != nil {
		logf("cleanup of merged requirements: %v", err)
		return false
	}
	deleted := 0
	for _, t := range list {
		if deleted >= limit {
			break
		}
		c := cleanerOf(t.id)
		if c == nil {
			continue
		}
		if err := c.RemoveSessionRepo(t.repo); err != nil {
			logf("cleanup of merged %s: remove session repo: %v", t.id, err)
			continue
		}
		deleted++
		mark(ctx, db, logf, t.id, `UPDATE requirements SET session_repo_state = 'released' WHERE id = ?`)
	}
	return deleted > 0
}
