package lifecycle

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/andrewrong/foreman/internal/spec/model"
	"github.com/andrewrong/foreman/internal/spec/validate"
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
		st, err := prereqState(ctx, tx, id)
		if err != nil {
			return nil, err
		}
		out = append(out, Prereq{id, st})
	}
	return out, nil
}

func prereqState(ctx context.Context, tx *sql.Tx, id string) (string, error) {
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
// dependency edges stay acyclic. batch holds the prerequisites of drafts that
// are about to be submitted in the same inbox pass (their ids count as existing
// and their edges as present); nil otherwise.
func CheckAfter(ctx context.Context, tx *sql.Tx, reqID string, after []string, batch map[string][]string) ([]string, error) {
	var problems []string
	for _, id := range after {
		if _, inBatch := batch[id]; inBatch {
			continue
		}
		st, err := prereqState(ctx, tx, id)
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
		if e, ok := batch[id]; ok {
			return e, nil
		}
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

// afterProblems is CheckAfter over the database, for a draft not yet stored.
func (dr *Drafts) afterProblems(ctx context.Context, reqID string, after []string, batch map[string][]string) []string {
	if len(after) == 0 {
		return nil
	}
	var problems []string
	err := dr.d.DB.Read(ctx, func(tx *sql.Tx) (err error) {
		problems, err = CheckAfter(ctx, tx, reqID, after, batch)
		return
	})
	if err != nil {
		return []string{fmt.Sprintf("after: cannot check the prerequisites: %v", err)}
	}
	return problems
}

// AddAfter adds prerequisites to a requirement that already exists (D-188,
// `foreman req after`), with the validation a draft gets. A prerequisite
// already listed is kept once. It returns the line for the owner.
func (dr *Drafts) AddAfter(ctx context.Context, reqID string, add []string) (string, error) {
	var all []string
	// Read, validate and write in one write transaction: SQLite serialises
	// writers, so of A after B and B after A at once the second sees the
	// first's edge and is refused as a cycle.
	err := dr.d.DB.Write(ctx, func(tx *sql.Tx) error {
		cur, err := After(ctx, tx, reqID)
		if err != nil {
			return err
		}
		var dropped, hasPR, allMerged bool
		err = tx.QueryRowContext(ctx, `SELECT COALESCE(dropped_reason, '') <> '',
			EXISTS (SELECT 1 FROM pull_requests WHERE req_id = ?1),
			NOT EXISTS (SELECT 1 FROM pull_requests WHERE req_id = ?1 AND state <> 'merged') FROM requirements WHERE id = ?1`, reqID).Scan(&dropped, &hasPR, &allMerged)
		if err == sql.ErrNoRows {
			return fmt.Errorf("需求 %s 不存在", reqID)
		}
		if err != nil {
			return err
		}
		if dropped || (hasPR && allMerged) {
			return fmt.Errorf("需求 %s 已放弃或已合并，不能再加前置", reqID)
		}
		all = model.AfterIDs(cur)
		for _, id := range add {
			if !slices.Contains(all, id) {
				all = append(all, id)
			}
		}
		edges, problems := validate.AfterShape(reqID, model.AfterOf(all))
		if len(problems) == 0 {
			problems, err = CheckAfter(ctx, tx, reqID, all, nil)
			if err != nil {
				return fmt.Errorf("after：无法检查前置：%w", err)
			}
		}
		if len(problems) > 0 {
			return fmt.Errorf("%s", strings.Join(problems, "；"))
		}
		return dr.d.Engine.SetAfterTx(ctx, tx, reqID, edges)
	})
	if err == sql.ErrNoRows {
		return "", fmt.Errorf("需求 %s 不存在", reqID)
	}
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%s 现在等待 %s 合并后再继续", reqID, strings.Join(all, "、")), nil
}

// RemoveAfter takes prerequisites off a requirement (D-188, `foreman req after
// rm`): the wait on them ends at once, the next Tick starts what was held. A
// prerequisite that is not listed is an error. It returns the line for the owner.
func (dr *Drafts) RemoveAfter(ctx context.Context, reqID string, rm []string) (string, error) {
	var cur []model.After
	err := dr.d.DB.Read(ctx, func(tx *sql.Tx) (err error) { cur, err = After(ctx, tx, reqID); return })
	if err == sql.ErrNoRows {
		return "", fmt.Errorf("需求 %s 不存在", reqID)
	}
	if err != nil {
		return "", err
	}
	left := model.AfterIDs(cur)
	for _, id := range rm {
		if !slices.Contains(left, id) {
			return "", fmt.Errorf("需求 %s 没有在等 %s", reqID, id)
		}
		left = slices.DeleteFunc(left, func(x string) bool { return x == id })
	}
	if err := dr.d.Engine.SetAfter(ctx, dr.d.DB, reqID, model.AfterOf(left)); err != nil {
		return "", err
	}
	if len(left) == 0 {
		return fmt.Sprintf("%s 不再等待任何前置，下一轮调度即继续", reqID), nil
	}
	return fmt.Sprintf("%s 现在只等待 %s 合并", reqID, strings.Join(left, "、")), nil
}

// orderInbox orders the drafts of one inbox pass so that a draft comes after
// the drafts it lists in `after` (D-188); the rest keep the name order. Drafts
// left over (a cycle among them, or depending on one) are returned apart.
func orderInbox(names []string, afterOf map[string][]string, idOf map[string]string) (ordered, stuck []string) {
	byID := map[string]string{} // req id -> file name
	for n, id := range idOf {
		byID[id] = n
	}
	done := map[string]bool{}
	pending := slices.Clone(names)
	for progress := true; progress && len(pending) > 0; {
		progress = false
		var rest []string
		for _, n := range pending {
			ready := true
			for _, p := range afterOf[n] {
				if pn, ok := byID[p]; ok && pn != n && !done[pn] {
					ready = false
				}
			}
			if ready {
				ordered = append(ordered, n)
				done[n] = true
				progress = true
			} else {
				rest = append(rest, n)
			}
		}
		pending = rest
	}
	return ordered, pending
}
