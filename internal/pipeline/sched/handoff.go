package sched

import (
	"context"
	"database/sql"
	"errors"

	"github.com/andrewrong/foreman/internal/pipeline/sched/rows"
)

// repairHandoff builds the handoff facts of a coder session that starts a repair
// round in a new session (D-301); nil when the requirement's machine says the
// session is not the first of a round. The diffstat is the requirement branch
// against the default branch, read by the workspace.
func (s *Scheduler) repairHandoff(ctx context.Context, st stepRow, req reqRow) (*rows.Handoff, error) {
	var kind string
	var round int
	var fresh bool
	err := s.d.DB.Read(ctx, func(tx *sql.Tx) error {
		e := tx.QueryRowContext(ctx, `SELECT COALESCE(json_extract(bp, '$.fresh_repair'), 0), COALESCE(json_extract(bp, '$.repair_kind'), ''),
			COALESCE(json_extract(bp, '$.repair_rounds'), 0) FROM requirements WHERE id = ?`, req.ID).Scan(&fresh, &kind, &round)
		if errors.Is(e, sql.ErrNoRows) {
			return nil
		}
		return e
	})
	if err != nil || !fresh {
		return nil, err
	}
	h := &rows.Handoff{Kind: kind, Round: round}
	p, spec, err := s.diffSpec(ctx, st, req)
	if err != nil {
		return h, nil
	}
	spec.Base, spec.Branch, spec.Items = "", req.Branch, nil
	if pk, ok := p.Workspace.(Packeter); ok {
		r := pk.Packet(ctx, spec)
		h.Stat, h.Range = r.Stat, r.Range
	}
	return h, nil
}
