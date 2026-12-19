package toolver

import (
	"context"
	"database/sql"

	"github.com/andrewrong/foreman/internal/store/sqlite"
)

// TitleMarker is in the title of every requirement NewDraft makes; OpenIn finds
// a project's unfinished tool requirements by it.
const TitleMarker = "tool versions to the central table"

// MiseModule is the module a requirement names in spec.current when it changes
// mise.toml; a requirement filed by hand for a tool upgrade is recognised by it.
const MiseModule = "mise.toml"

// OpenIn is Deps.Open over the work store: whether the project has a requirement
// that is not dropped and not merged and either carries the planner's own title
// marker or names mise.toml in spec.current (an owner's hand-filed upgrade). It is judged
// from the stored requirements themselves, so a crash between the submit and the
// planner's own record does not lead to a second requirement.
func OpenIn(work *sqlite.DB) func(ctx context.Context, project string) (bool, error) {
	return func(ctx context.Context, project string) (open bool, err error) {
		err = work.Read(ctx, func(tx *sql.Tx) error {
			return tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM requirements r
				WHERE substr(r.id, 1, ?) = ?
				AND (instr(COALESCE(json_extract(r.spec, '$.title'), ''), ?) > 0
					OR EXISTS (SELECT 1 FROM json_each(COALESCE(json_extract(r.spec, '$.current'), '[]')) c
						WHERE json_extract(c.value, '$.module') = ?))
				AND COALESCE(r.dropped_reason, '') = ''
				AND NOT (EXISTS (SELECT 1 FROM pull_requests p WHERE p.req_id = r.id) AND NOT EXISTS (SELECT 1 FROM pull_requests p WHERE p.req_id = r.id AND p.state <> 'merged'))
				AND NOT (r.flow = 'blueprint' AND COALESCE(json_extract(r.bp, '$.state'), '') IN ('done', 'dropped', 'rejected')))`,
				len(project)+3, "R-"+project+"-", TitleMarker, MiseModule).Scan(&open)
		})
		return open, err
	}
}
