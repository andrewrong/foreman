package stages

import (
	"context"
	"database/sql"
	"fmt"

	"github.com/andrewrong/foreman/internal/store/sqlite"
	"github.com/andrewrong/foreman/internal/workspace/git"
)

// BranchHead reads the head commit of a requirement's branch in its session
// repository: the head a blueprint hold records and an owner grant compares (D-223).
func BranchHead(db *sqlite.DB, r *git.Runner) func(ctx context.Context, reqID string) (string, error) {
	return func(ctx context.Context, reqID string) (string, error) {
		var branch, repo string
		if err := db.Read(ctx, func(tx *sql.Tx) error {
			return tx.QueryRowContext(ctx, `SELECT branch, COALESCE(session_repo, '') FROM requirements WHERE id = ?`, reqID).Scan(&branch, &repo)
		}); err != nil {
			return "", err
		}
		if repo == "" || branch == "" {
			return "", fmt.Errorf("%s has no session repository to read the branch head from", reqID)
		}
		return r.Line(ctx, repo, "rev-parse", "--verify", "--end-of-options", "refs/heads/"+branch+"^{commit}")
	}
}
