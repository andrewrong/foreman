package model

import (
	"context"
	"database/sql"
	"encoding/json"
)

// ReqContext reads what ReqLine needs about a requirement from work.db: the
// title and goal of its spec and the number of its pull request (0 when it has
// none). A requirement that is not there gives empty values, so a notice still
// carries its id.
func ReqContext(ctx context.Context, q interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}, id string) (title, goal string, pr int) {
	var raw string
	if err := q.QueryRowContext(ctx, `SELECT spec FROM requirements WHERE id = ?`, id).Scan(&raw); err == nil {
		var s struct{ Title, Goal string }
		_ = json.Unmarshal([]byte(raw), &s)
		title, goal = s.Title, s.Goal
	}
	_ = q.QueryRowContext(ctx, `SELECT number FROM pull_requests WHERE req_id = ? AND number > 0 ORDER BY number DESC LIMIT 1`, id).Scan(&pr)
	return title, goal, pr
}

// ReqLineTx is ReqLine with the context read from work.db.
func ReqLineTx(ctx context.Context, q interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}, id, text string) string {
	title, goal, pr := ReqContext(ctx, q, id)
	return ReqLine(id, title, goal, pr, text)
}
