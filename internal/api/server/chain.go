package server

import (
	"context"
	"database/sql"

	"github.com/andrewrong/foreman/internal/spec/model"
)

// The steps of a requirement's chain (D-572). "live" is only reached when the
// running service contains the merge: req_live.state is 'live' (D-331), set by
// the keeper's report of a good deploy or at merge when nothing needs deploying.
const (
	ChainProposed = "proposed" // submitted, no Run has started and no PR yet
	ChainDev      = "dev"      // a Run has started, not merged
	ChainMerged   = "merged"   // merged, the service does not contain it yet
	ChainLive     = "live"     // merged and running
)

// fillChain sets Chain and MergeSHA of each requirement from what is stored:
// the derived phase, the first Run and the req_live row. It reads, polls nothing.
func fillChain(ctx context.Context, tx *sql.Tx, reqs []Req) error {
	type merge struct{ sha, state string }
	rows, err := tx.QueryContext(ctx, `SELECT req_id, merge_sha, state FROM req_live`)
	if err != nil {
		return err
	}
	defer rows.Close()
	merges := map[string]merge{}
	for rows.Next() {
		var id string
		var m merge
		if err := rows.Scan(&id, &m.sha, &m.state); err != nil {
			return err
		}
		merges[id] = m
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for i := range reqs {
		r := &reqs[i]
		m, merged := merges[r.ID]
		r.MergeSHA = m.sha
		switch {
		case r.Phase == string(model.PhaseDropped) || r.Phase == string(model.PhaseDraft) || r.Phase == "rejected":
			r.Chain = ""
		case merged && m.state == "live":
			r.Chain = ChainLive
		case merged, r.Phase == string(model.PhaseReporting):
			r.Chain = ChainMerged
		case r.Phase == string(model.PhaseDone):
			r.Chain = ChainLive // a done row without req_live has nothing to wait for (D-331)
		case r.LastRun.IsZero() && r.PR == nil:
			r.Chain = ChainProposed
		default:
			r.Chain = ChainDev
		}
	}
	return nil
}
