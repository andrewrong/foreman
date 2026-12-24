package bpapply

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"slices"

	"github.com/andrewrong/foreman/internal/spec/model"
)

// Prerequisite states (D-188). Merged follows the derived phase of E-REQ: the
// requirement has a pull request and all of them are merged.
const (
	PrereqMerged  = "merged"
	PrereqOpen    = "open"    // submitted, not merged, not dropped
	PrereqDraft   = "draft"   // not submitted yet
	PrereqDropped = "dropped" // dropped_reason set
	PrereqMissing = "missing" // no such requirement
)

// Prereq is one prerequisite of a requirement and where it stands.
type Prereq struct{ ID, State string }

// Satisfied is true only for a merged prerequisite.
func (p Prereq) Satisfied() bool { return p.State == PrereqMerged }

// Gone is true for a prerequisite that will never merge (dropped or missing).
func (p Prereq) Gone() bool { return p.State == PrereqDropped || p.State == PrereqMissing }

// After returns the prerequisite edges stored for reqID.
func After(ctx context.Context, tx *sql.Tx, reqID string) ([]model.After, error) {
	var raw string
	if err := tx.QueryRowContext(ctx, `SELECT after FROM requirements WHERE id = ?`, reqID).Scan(&raw); err != nil {
		return nil, err
	}
	var edges []model.After
	return edges, json.Unmarshal([]byte(raw), &edges)
}

// PrereqStates reports the state of every prerequisite of reqID (D-188), in
// the order they are listed. It is the one definition the scheduler, the
// validation and `foreman status` share.
func PrereqStates(ctx context.Context, tx *sql.Tx, reqID string) ([]Prereq, error) {
	edges, err := After(ctx, tx, reqID)
	if err != nil {
		return nil, err
	}
	out := make([]Prereq, 0, len(edges))
	for _, id := range model.AfterIDs(edges) {
		st, err := PrereqState(ctx, tx, id)
		if err != nil {
			return nil, err
		}
		out = append(out, Prereq{id, st})
	}
	return out, nil
}

func PrereqState(ctx context.Context, tx *sql.Tx, id string) (string, error) {
	var status string
	var dropped, hasPR, allMerged bool
	err := tx.QueryRowContext(ctx, `SELECT r.status, COALESCE(r.dropped_reason, '') <> '',
		EXISTS (SELECT 1 FROM pull_requests p WHERE p.req_id = r.id),
		NOT EXISTS (SELECT 1 FROM pull_requests p WHERE p.req_id = r.id AND p.state <> 'merged')
		FROM requirements r WHERE r.id = ?`, id).Scan(&status, &dropped, &hasPR, &allMerged)
	switch {
	case err == sql.ErrNoRows:
		return PrereqMissing, nil
	case err != nil:
		return "", err
	case hasPR && allMerged:
		return PrereqMerged, nil
	case dropped:
		return PrereqDropped, nil
	case status == string(model.StatusDraft):
		return PrereqDraft, nil
	}
	return PrereqOpen, nil
}

// CheckAfter is every reason the requirement reqID may not have the
// prerequisites after (D-188): the rules of validate (shape), and with the
// database that each exists, is submitted and not dropped, and that the
// dependency edges stay acyclic. Drafts of one inbox pass are submitted
// prerequisites first (orderInbox), so each is already stored when a later
// draft is checked.
func CheckAfter(ctx context.Context, tx *sql.Tx, reqID string, after []string) ([]string, error) {
	var problems []string
	for _, id := range after {
		st, err := PrereqState(ctx, tx, id)
		if err != nil {
			return nil, err
		}
		switch st {
		case PrereqMissing:
			problems = append(problems, fmt.Sprintf("after：%q 不存在", id))
		case PrereqDraft:
			problems = append(problems, fmt.Sprintf("after：%q 还没有提交（草稿态，可能永远不提交）", id))
		case PrereqDropped:
			problems = append(problems, fmt.Sprintf("after：%q 已被放弃，永远不会合并", id))
		}
	}
	// A cycle: reqID reachable from one of its prerequisites.
	edges := func(id string) ([]string, error) {
		var raw sql.NullString
		err := tx.QueryRowContext(ctx, `SELECT after FROM requirements WHERE id = ?`, id).Scan(&raw)
		if err == sql.ErrNoRows {
			return nil, nil
		}
		var out []model.After
		if err == nil && raw.Valid {
			err = json.Unmarshal([]byte(raw.String), &out)
		}
		return model.AfterIDs(out), err
	}
	seen := map[string]bool{}
	stack := slices.Clone(after)
	for len(stack) > 0 {
		id := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		if id == reqID {
			problems = append(problems, fmt.Sprintf("after：%s 的前置最终又指回 %s，形成环", reqID, reqID))
			break
		}
		if seen[id] {
			continue
		}
		seen[id] = true
		next, err := edges(id)
		if err != nil {
			return nil, err
		}
		stack = append(stack, next...)
	}
	return problems, nil
}
