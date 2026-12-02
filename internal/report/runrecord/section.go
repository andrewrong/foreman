package runrecord

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"time"
)

func kindLabel(kind string) string {
	switch kind {
	case KindCIFirstFail:
		return "首轮 CI 失败"
	case KindManual:
		return "有人工介入"
	case KindRetries:
		return "重试偏多"
	}
	return kind
}

// Section is the "需求记录" part of the 9:00 digest (D-194 4): what finished
// yesterday (local day), the owner's two numbers (manual interventions and
// first-round CI passes) and the notes not reported yet. It is empty when
// there is nothing to say. ack marks the shown notes as reported; the caller
// runs it after the digest was sent.
func (r *Recorder) Section(ctx context.Context) (text string, ack func(context.Context) error, err error) {
	n := r.Clock.Now().In(r.loc())
	today := time.Date(n.Year(), n.Month(), n.Day(), 0, 0, 0, 0, r.loc())
	from, to := today.AddDate(0, 0, -1).UTC().Format(timeLayout), today.UTC().Format(timeLayout)
	var done, merged, dropped, cancelled, interventions, pass, fail int
	type note struct {
		id         int64
		kind, text string
	}
	var notes []note
	err = r.DB.Read(ctx, func(tx *sql.Tx) error {
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*), COALESCE(SUM(outcome = 'merged'), 0), COALESCE(SUM(outcome = 'dropped'), 0),
			COALESCE(SUM(outcome = 'cancelled'), 0), COALESCE(SUM(interventions), 0),
			COALESCE(SUM(first_ci = 'pass'), 0), COALESCE(SUM(first_ci = 'fail'), 0)
			FROM run_records WHERE finished_at >= ? AND finished_at < ?`, from, to).
			Scan(&done, &merged, &dropped, &cancelled, &interventions, &pass, &fail); err != nil {
			return err
		}
		rows, err := tx.QueryContext(ctx, `SELECT id, kind, note FROM run_notes WHERE reported = 0 ORDER BY day, id`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var x note
			if err := rows.Scan(&x.id, &x.kind, &x.text); err != nil {
				return err
			}
			notes = append(notes, x)
		}
		return rows.Err()
	})
	if err != nil {
		return "", nil, fmt.Errorf("runrecord: section: %w", err)
	}
	if done == 0 && len(notes) == 0 {
		return "", nil, nil
	}
	var b strings.Builder
	b.WriteString("\n需求记录\n")
	if done > 0 {
		fmt.Fprintf(&b, "  昨日结束 %d 个（合并 %d、放弃 %d、取消 %d）\n", done, merged, dropped, cancelled)
		fmt.Fprintf(&b, "  人工介入 %d 次\n", interventions)
		fmt.Fprintf(&b, "  首轮 CI 通过 %d / %d 个（无 CI 记录的不计）\n", pass, pass+fail)
	}
	for _, x := range notes {
		fmt.Fprintf(&b, "  建议（%s）：%s\n", kindLabel(x.kind), x.text)
	}
	ack = func(ctx context.Context) error {
		return r.DB.Write(ctx, func(tx *sql.Tx) error {
			for _, x := range notes {
				if _, err := tx.ExecContext(ctx, `UPDATE run_notes SET reported = 1 WHERE id = ?`, x.id); err != nil {
					return err
				}
			}
			return nil
		})
	}
	return b.String(), ack, nil
}
