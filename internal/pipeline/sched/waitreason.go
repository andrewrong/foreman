package sched

import (
	"context"
	"database/sql"
	"errors"
	"strings"
)

// recordWaitReasons keeps bp.wait_cause of every requirement waiting to start
// at what holds it now (D-729), and drops it from the ones that no longer wait.
// It changes no state: `foreman req`, status and the web page read it.
func (s *Scheduler) recordWaitReasons(ctx context.Context) error {
	type row struct {
		id, cause string
		waits     bool
	}
	var rows []row
	if err := s.d.DB.Read(ctx, func(tx *sql.Tx) error {
		rs, err := tx.QueryContext(ctx, `SELECT id, COALESCE(json_extract(bp, '$.wait_cause'), ''),
			COALESCE(json_extract(bp, '$.state') = 'queued' OR (json_extract(bp, '$.state') = 'waiting' AND json_extract(bp, '$.reason') = 'quota'), 0)
			FROM requirements WHERE flow = 'blueprint' AND status <> 'draft'`)
		if err != nil {
			return err
		}
		defer rs.Close()
		for rs.Next() {
			var r row
			if err := rs.Scan(&r.id, &r.cause, &r.waits); err != nil {
				return err
			}
			rows = append(rows, r)
		}
		return rs.Err()
	}); err != nil {
		return err
	}
	var errs []error
	for _, r := range rows {
		cause := ""
		if r.waits {
			cause = s.waitReason(r.id)
		}
		if cause == r.cause {
			continue
		}
		q, args := `UPDATE requirements SET bp = json_set(bp, '$.wait_cause', ?) WHERE id = ?`, []any{cause, r.id}
		if cause == "" {
			q, args = `UPDATE requirements SET bp = json_remove(bp, '$.wait_cause') WHERE id = ?`, args[1:]
		}
		errs = append(errs, s.d.DB.Write(ctx, func(tx *sql.Tx) error {
			_, err := tx.ExecContext(ctx, q, args...)
			return err
		}))
	}
	return errors.Join(errs...)
}

// waitReason is, in Chinese for the owner, what keeps the requirement from
// starting now, asked in the order BPHost.Acquire refuses in; "" when nothing
// known does.
func (s *Scheduler) waitReason(id string) string {
	p := s.pj(id)
	if p == nil {
		return "项目未被服务：foreman 本次启动跳过了它，或配置里已没有它（见 foreman status 的启动自检，由主窗口处理）"
	}
	if !p.Open() || (p.Held != nil && p.Held()) {
		why := "接入检查未通过（详情见 foreman status）"
		if p.Unserved != nil {
			if u := p.Unserved(); u != "" {
				why = u
			}
		}
		return "项目未被服务：" + why
	}
	if p.CodeOpen != nil && !p.CodeOpen() {
		return "主干健康闸门关闭：默认分支自己的 L0 检查没通过，修好主分支后自动继续"
	}
	if s.d.QuotaPausedUntil != nil {
		if until := s.d.QuotaPausedUntil(); !until.IsZero() {
			return "模型额度用尽，暂停派发，预计 " + until.Local().Format("01-02 15:04") + " 恢复"
		}
	}
	s.obsMu.Lock()
	gated := s.gateWait[id+"/S1"]
	s.obsMu.Unlock()
	switch {
	case strings.HasPrefix(gated, "slot_full:"):
		return "没有空闲的开发会话槽位，等正在跑的会话结束"
	case gated != "":
		return "资源闸门未放行：" + gated
	}
	return ""
}
