package bpapply

import (
	"context"
	"database/sql"

	"github.com/andrewrong/foreman/internal/store/sqlite"
)

// Cleaner is what the cleanup of a dropped requirement asks of the outside
// world, for one project. The composition root implements it over the forge
// and the session repositories; every call treats a resource that is already
// gone as done (state-machine.yaml reconciler: "资源不存在即完成").
type Cleaner interface {
	// RemoveSessionRepo deletes the session repository at dir.
	RemoveSessionRepo(dir string) error
	// PRClose closes the requirement's pull request number.
	PRClose(ctx context.Context, reqID string, number int) error
	// RefDelete deletes the requirement's remote branch.
	RefDelete(ctx context.Context, reqID, branch string) error
	// SweepRefs removes the branches and refs a finished requirement left
	// behind; a cancelled one keeps what is found nowhere else.
	SweepRefs(ctx context.Context, reqID string, cancelled bool, pr int) error
}

// droppedReq is a dropped requirement with something left to clean.
type droppedReq struct {
	id, branch, repo, repoState string
	number                      int
	prOpen, live                bool
}

// releasable: its session repository is still there and no Run uses it.
func (t droppedReq) releasable() bool {
	return !t.live && t.repo != "" && (t.repoState == "active" || t.repoState == "releasing")
}

// removeRepo removes the session repository and records it; a failure leaves it
// for the next pass. It reports whether the repository was removed.
func removeRepo(ctx context.Context, db *sqlite.DB, c Cleaner, t droppedReq, logf func(string, ...any)) bool {
	if err := c.RemoveSessionRepo(t.repo); err != nil {
		logf("cleanup of %s: remove session repo: %v", t.id, err)
		return false
	}
	mark(ctx, db, logf, t.id, `UPDATE requirements SET session_repo_state = 'released' WHERE id = ?`)
	return true
}

// CleanDropped is the reconciler row "dropped with a session repository, an
// open pull request or a remote branch": delete the session repository, close
// the pull request, delete the remote branch. cleanerOf returns the Cleaner of
// the requirement's project, nil when there is none. The done markers are
// E-REQ.session_repo_state=released and E-PR.state=closed, written only after
// the calls succeeded, so a pass over a cleaned requirement does nothing and a
// failure is simply tried again on the next pass. Failures are logged, never
// returned: cleanup must not hold the other phases back. The session
// repository stays while a Run of the requirement has not ended (its session
// may still be using it); the pull request and the branch do not wait. It
// reports whether a call succeeded. A dropped bundle is cleaned like any
// dropped requirement: nothing is kept (D-598).
func CleanDropped(ctx context.Context, db *sqlite.DB, cleanerOf func(reqID string) Cleaner, logf func(format string, args ...any)) bool {
	var list []droppedReq
	err := db.Read(ctx, func(tx *sql.Tx) error {
		const live = `EXISTS (SELECT 1 FROM runs u WHERE u.req_id = r.id AND u.status IN ('pending', 'running', 'killing'))`
		rows, err := tx.QueryContext(ctx, `SELECT r.id, r.branch, COALESCE(r.session_repo, ''), r.session_repo_state,
				COALESCE(p.number, 0), COALESCE(p.state, '') = 'open', `+live+`
			FROM requirements r LEFT JOIN pull_requests p ON p.req_id = r.id
			WHERE COALESCE(r.dropped_reason, '') <> ''
			  AND ((COALESCE(r.session_repo, '') <> '' AND r.session_repo_state IN ('active', 'releasing') AND NOT `+live+`)
			    OR (COALESCE(p.number, 0) > 0 AND p.state = 'open'))
			ORDER BY r.id`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var t droppedReq
			if err := rows.Scan(&t.id, &t.branch, &t.repo, &t.repoState, &t.number, &t.prOpen, &t.live); err != nil {
				return err
			}
			list = append(list, t)
		}
		return rows.Err()
	})
	if err != nil {
		logf("cleanup of dropped requirements: %v", err)
		return false
	}
	did := false
	for _, t := range list {
		c := cleanerOf(t.id)
		if c == nil {
			continue
		}
		if t.releasable() && removeRepo(ctx, db, c, t, logf) {
			did = true
		}
		if t.prOpen && t.number > 0 {
			if err := c.PRClose(ctx, t.id, t.number); err != nil {
				logf("cleanup of %s: close PR #%d: %v", t.id, t.number, err)
			} else if err := c.RefDelete(ctx, t.id, t.branch); err != nil {
				logf("cleanup of %s: delete remote branch %s: %v", t.id, t.branch, err)
			} else {
				did = true
				mark(ctx, db, logf, t.id, `UPDATE pull_requests SET state = 'closed' WHERE req_id = ?`)
			}
		}
	}
	return did
}

func mark(ctx context.Context, db *sqlite.DB, logf func(string, ...any), reqID, query string) {
	err := db.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, query, reqID)
		return err
	})
	if err != nil {
		logf("cleanup of %s: record: %v", reqID, err)
	}
}
