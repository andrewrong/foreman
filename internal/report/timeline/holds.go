package timeline

import (
	"context"
	"database/sql"
	"strings"
	"time"
)

// loadHolds turns the asks of the requirement into hold stretches (D-541): an
// ask is open from sent_at to closed_at. An ask closed before closed_at was
// stored has no end; it is cut at the next Run start and says so.
func loadHolds(ctx context.Context, tx *sql.Tx, in *Input) error {
	hand, err := handoffClasses(ctx, tx, in.Req)
	if err != nil {
		return err
	}
	q, err := tx.QueryContext(ctx, `SELECT id, h_item, checked, status, sent_at, coalesce(closed_at, '') FROM asks WHERE req_id = ? ORDER BY sent_at`, in.Req)
	if err != nil {
		return err
	}
	defer q.Close()
	for q.Next() {
		var id, h, checked, status, sent, closed string
		if err := q.Scan(&id, &h, &checked, &status, &sent, &closed); err != nil {
			return err
		}
		hd := Hold{}
		hd.Start, _ = time.Parse(time.RFC3339Nano, sent)
		kind := strings.TrimPrefix(strings.TrimPrefix(checked, "蓝图状态机 "), "hold_")
		if kind == "" {
			kind = "handed_off"
		}
		hd.Reason = "询问 " + id + "（" + h + "，hold_" + kind
		for at, class := range hand {
			if d := hd.Start.Sub(at); d > -5*time.Second && d < 5*time.Second {
				hd.Reason += "，" + class
			}
		}
		hd.Reason += "）"
		switch {
		case closed != "":
			hd.End, _ = time.Parse(time.RFC3339Nano, closed)
		case status != "open":
			hd.End = nextRunStart(in.Runs, hd.Start)
			hd.Reason += "，结束时刻未记录，算到下一个 Run 开始"
		}
		in.Holds = append(in.Holds, hd)
	}
	return q.Err()
}

func nextRunStart(runs []Run, after time.Time) (next time.Time) {
	for _, r := range runs {
		if r.Start.After(after) && (next.IsZero() || r.Start.Before(next)) {
			next = r.Start
		}
	}
	return next
}

func handoffClasses(ctx context.Context, tx *sql.Tx, req string) (map[time.Time]string, error) {
	q, err := tx.QueryContext(ctx, `SELECT raised_at, class FROM handoffs WHERE req_id = ?`, req)
	if err != nil {
		return nil, err
	}
	defer q.Close()
	out := map[time.Time]string{}
	for q.Next() {
		var at, class string
		if err := q.Scan(&at, &class); err != nil {
			return nil, err
		}
		if t, err := time.Parse(time.RFC3339Nano, at); err == nil {
			out[t] = class
		}
	}
	return out, q.Err()
}
