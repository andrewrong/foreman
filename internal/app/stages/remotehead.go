package stages

import (
	"context"
	"database/sql"
	"fmt"

	"github.com/andrewrong/foreman/internal/spec/model"
	"github.com/andrewrong/foreman/internal/store/sqlite"
	"github.com/andrewrong/foreman/internal/workspace/session"
)

// RemoteHead reads the head of a requirement's branch as the remote sees it:
// the head of the pull request a CI hand-off records, which can be a commit
// integrate pushed that the session repository never saw (D-318). mirror maps a
// project name to its mirror, nil when the project is not served.
func RemoteHead(db *sqlite.DB, mirror func(project string) *session.Mirror) func(ctx context.Context, reqID string) (string, error) {
	return func(ctx context.Context, reqID string) (string, error) {
		var branch string
		if err := db.Read(ctx, func(tx *sql.Tx) error {
			return tx.QueryRowContext(ctx, `SELECT branch FROM requirements WHERE id = ?`, reqID).Scan(&branch)
		}); err != nil {
			return "", err
		}
		m := mirror(model.ProjectOf(reqID))
		if m == nil || branch == "" {
			return "", fmt.Errorf("%s has no remote to read the branch head from", reqID)
		}
		return m.RemoteHead(ctx, branch)
	}
}
