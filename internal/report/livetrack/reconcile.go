package livetrack

import (
	"context"
	"database/sql"
	"encoding/json"
	"time"
)

// Pending is a merged requirement that is not live yet: what a deployed
// version has to be asked about it.
type Pending struct {
	Req
	MergeSHA string
	Files    []string // what the merge changed; empty when unknown
}

// Carried answers, for one pending requirement, the deployed commit that
// carries it live: every service its change deploys runs a commit that
// contains the merge commit. ok is false when some such service does not (yet).
type Carried func(ctx context.Context, p Pending) (commit string, ok bool, err error)

// Reconcile marks live, as a deploy (how = deploy, live_commit = the commit
// carried names), the pending requirements of project (all projects when
// empty) that carried says a deployed version holds, and returns them. The
// requirements that need no deploy are completed first, so they are not
// reported as made live by this pass. It is the one way a requirement becomes
// live by a deploy (D-416): the keeper's deploy report and foremand's own pass
// over the services' current versions both end here. The questions to carried
// (git) are asked outside any transaction.
func (t *Tracker) Reconcile(ctx context.Context, project string, carried Carried) ([]Req, error) {
	var any bool
	if err := t.DB.Read(ctx, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM req_live WHERE state = 'pending')`).Scan(&any)
	}); err != nil || !any { // the every-tick pass costs one indexed read when nothing waits
		return nil, err
	}
	if err := t.Classify(ctx); err != nil {
		return nil, err
	}
	var pending []Pending
	err := t.DB.Read(ctx, func(tx *sql.Tx) error {
		rs, err := tx.QueryContext(ctx, `SELECT l.req_id, l.project, l.merged_at, l.merge_sha, l.files, COALESCE(json_extract(r.spec, '$.title'), '')
			FROM req_live l JOIN requirements r ON r.id = l.req_id WHERE l.state = 'pending' AND (? = '' OR l.project = ?) ORDER BY l.merged_at, l.req_id`, project, project)
		if err != nil {
			return err
		}
		defer rs.Close()
		for rs.Next() {
			var p Pending
			var at, files string
			if err := rs.Scan(&p.ID, &p.Project, &at, &p.MergeSHA, &files, &p.Title); err != nil {
				return err
			}
			p.MergedAt, _ = time.Parse(timeLayout, at)
			_ = json.Unmarshal([]byte(files), &p.Files)
			pending = append(pending, p)
		}
		return rs.Err()
	})
	if err != nil {
		return nil, err
	}
	type hit struct {
		Req
		commit string
	}
	var hits []hit
	for _, p := range pending {
		if p.MergeSHA == "" {
			continue
		}
		commit, ok, err := carried(ctx, p)
		if err != nil {
			return nil, err
		}
		if ok {
			hits = append(hits, hit{p.Req, commit})
		}
	}
	if len(hits) == 0 {
		return nil, nil
	}
	var out []Req
	err = t.DB.Write(ctx, func(tx *sql.Tx) error {
		for _, h := range hits {
			res, err := tx.ExecContext(ctx, `UPDATE req_live SET state = 'live', how = 'deploy', live_at = ?, live_commit = ? WHERE req_id = ? AND state = 'pending'`, t.now(), h.commit, h.ID)
			if err != nil {
				return err
			}
			if n, _ := res.RowsAffected(); n == 0 {
				continue
			}
			if err := queueLive(ctx, tx, h.ID, h.commit, t.now()); err != nil {
				return err
			}
			out = append(out, h.Req)
		}
		return nil
	})
	return out, err
}
