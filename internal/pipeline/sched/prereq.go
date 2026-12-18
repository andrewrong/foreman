package sched

import (
	"context"
	"database/sql"

	"github.com/andrewrong/foreman/internal/pipeline/sched/rows"
)

// mergedPrereqs are the merged `after` prerequisites of the requirement for the
// coder's brief (D-512): D-413 puts them into the session repo, and the coder is
// told where, so it does not look for the id in `git log` (the squash commit's
// subject is the requirement title) and report a spec conflict.
func (s *Scheduler) mergedPrereqs(ctx context.Context, reqID string) (out []Prereq, err error) {
	err = s.d.DB.Read(ctx, func(tx *sql.Tx) (e error) {
		out, e = rows.MergedPrereqs(ctx, tx, reqID)
		return e
	})
	return out, err
}
