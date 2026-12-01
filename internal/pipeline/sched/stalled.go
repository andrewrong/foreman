package sched

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	rw "github.com/andrewrong/foreman/internal/pipeline/sched/rows"
)

// defaultStalledAfter is deadlines.queued_alert's default (D-153); Deps.QueuedAlert
// overrides it.
const defaultStalledAfter = time.Hour

// alertStalled is the reconciler row "requirement-level stall" (D-172). Two
// places had no exit and no alert once D-141, D-151 and D-153 were in:
//   - a planner or rescuer Run that stays pending (the Gate never grants it a
//     session slot; the steps' S09 alert only covers queued steps): one notice
//     per Run once it has been pending longer than the queued alert time;
//   - a requirement in the derived phase "stalled" (hold none, every step ended,
//     the pull request not merged: DT-1 and DT-2 have nothing to fire), which
//     entities.yaml says must alert: one notice per requirement, once it has been
//     seen stalled for the same time (first sight is kept in memory, so a restart
//     starts the count again).
//
// Both are notices only (notify_queue, kind "stalled"); nothing changes state.
// A drain holds Runs back on purpose, so nothing is reported while it lasts.
func (s *Scheduler) alertStalled(ctx context.Context) (bool, error) {
	if s.d.Halted != nil && s.d.Halted() {
		return false, nil
	}
	after := s.d.QueuedAlert
	if after <= 0 {
		after = defaultStalledAfter
	}
	now := s.d.Clock.Now()
	var found []stall
	err := s.d.DB.Read(ctx, func(tx *sql.Tx) error {
		var err error
		if found, err = pendingStalls(ctx, tx, now.Add(-after), after); err != nil {
			return err
		}
		more, err := requirementStalls(ctx, tx)
		found = append(found, more...)
		return err
	})
	if err != nil {
		return false, err
	}
	s.mu.Lock()
	if s.stalledSeen == nil {
		s.stalledSeen = map[string]time.Time{}
	}
	var todo []stall
	live := map[string]bool{}
	for _, f := range found {
		if s.pj(f.req) == nil {
			continue
		}
		if f.since {
			live[f.subject] = true
			first, seen := s.stalledSeen[f.subject]
			if !seen {
				s.stalledSeen[f.subject] = now
			}
			if !seen || now.Sub(first) < after {
				continue
			}
		}
		todo = append(todo, f)
	}
	for id := range s.stalledSeen {
		if !live[id] {
			delete(s.stalledSeen, id)
		}
	}
	s.mu.Unlock()
	if len(todo) == 0 {
		return false, nil
	}
	err = s.d.DB.Write(ctx, func(tx *sql.Tx) error {
		for _, f := range todo {
			if _, err := tx.ExecContext(ctx, `INSERT INTO notify_queue (kind, req_id, subject, message, created_at) VALUES ('stalled', ?, ?, ?, ?)`,
				f.req, f.subject, f.msg, now.UTC().Format(rw.TimeLayout)); err != nil {
				return err
			}
		}
		return nil
	})
	return err == nil, err
}

// stall is one notice to send; since says it is a requirement stall, which must
// have lasted before it is reported.
type stall struct {
	req, subject, msg string
	since             bool
}

func pendingStalls(ctx context.Context, tx *sql.Tx, before time.Time, after time.Duration) ([]stall, error) {
	rows, err := tx.QueryContext(ctx, `SELECT r.req_id, r.id, r.role FROM runs r
		JOIN requirements q ON q.id = r.req_id
		WHERE r.role IN ('planner', 'rescuer') AND r.status = 'pending' AND r.started_at <= ? AND q.status = 'submitted'
		AND NOT EXISTS (SELECT 1 FROM notify_queue n WHERE n.kind = 'stalled' AND n.subject = r.id)`,
		before.UTC().Format(rw.TimeLayout))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []stall
	for rows.Next() {
		var req, id, role string
		if err := rows.Scan(&req, &id, &role); err != nil {
			return nil, err
		}
		name := map[string]string{"planner": "规划", "rescuer": "救援"}[role]
		out = append(out, stall{req, id, fmt.Sprintf("需求 %s 的%s会话（%s）已排队超过 %s 仍未启动", req, name, id, after), false})
	}
	return out, rows.Err()
}

func requirementStalls(ctx context.Context, tx *sql.Tx) ([]stall, error) {
	rows, err := tx.QueryContext(ctx, `SELECT q.id FROM requirements q
		WHERE q.status = 'submitted' AND q.hold = 'none' AND q.parked = 0 AND COALESCE(q.dropped_reason, '') = ''
		AND EXISTS (SELECT 1 FROM steps s WHERE s.req_id = q.id)
		AND NOT EXISTS (SELECT 1 FROM steps s WHERE s.req_id = q.id AND s.state NOT IN ('done', 'dropped'))
		AND NOT (EXISTS (SELECT 1 FROM pull_requests p WHERE p.req_id = q.id)
			AND NOT EXISTS (SELECT 1 FROM pull_requests p WHERE p.req_id = q.id AND p.state <> 'merged'))
		AND NOT EXISTS (SELECT 1 FROM notify_queue n WHERE n.kind = 'stalled' AND n.subject = q.id)`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []stall
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, stall{id, id, fmt.Sprintf("需求 %s 停滞：所有步骤都已结束，但拉取请求没有合并，也没有后续动作；请查看 foreman status", id), true})
	}
	return out, rows.Err()
}
