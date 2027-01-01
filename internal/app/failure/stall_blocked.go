package failure

import (
	"context"
	"database/sql"
	"strings"
)

// unstarted lists the project's accepted requirements that have not started.
func (s Stalls) unstarted(ctx context.Context, project string) (ids []string) {
	err := s.Work.Read(ctx, func(tx *sql.Tx) error {
		rs, err := tx.QueryContext(ctx, `SELECT id FROM requirements WHERE id LIKE ? AND status <> 'draft'
			AND (json_extract(bp, '$.state') = 'queued' OR (json_extract(bp, '$.state') = 'waiting' AND json_extract(bp, '$.reason') IN ('quota', 'deps'))) ORDER BY id`, "R-"+project+"-%")
		if err != nil {
			return err
		}
		defer rs.Close()
		for rs.Next() {
			var id string
			if err := rs.Scan(&id); err != nil {
				return err
			}
			ids = append(ids, id)
		}
		return rs.Err()
	})
	if err != nil {
		s.logf("stall unstarted %s: %v", project, err)
	}
	return ids
}

// deliverBlocked tells the main window, the project's windows and the owner
// that a project's requirements cannot start (D-729). The owner gets one notice,
// which says how to reach the windows that were not reached.
func (s Stalls) deliverBlocked(ctx context.Context, st Stall, text string) error {
	if err := s.Main(ctx, text); err != nil {
		return err
	}
	s.pushMain(text)
	ids, err := s.Leave(st.Project, text)
	if err != nil {
		return err
	}
	var idle []string
	for _, id := range ids {
		if up, err := s.Running(id); err != nil || !up || s.wake(id) != nil {
			idle = append(idle, id)
		}
	}
	switch {
	case len(ids) == 0:
		text += "\n这个项目没有需求窗口，可以执行 foreman window add 开一个。"
	case len(idle) > 0:
		text += "\n留言已放进需求窗口的信箱；窗口 " + strings.Join(idle, "、") + " 没叫醒，执行 foreman window " + idle[0] + " 打开它。"
	default:
		text += "\n已通知需求窗口 " + strings.Join(ids, "、") + "。"
	}
	return s.Owner(ctx, text)
}
