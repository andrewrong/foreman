package server

import (
	"context"
	"strings"
	"testing"
	"time"
)

// test:status-collects-recent-rejections (D-290): a rejected inbox draft is no
// longer pushed to Telegram, so status lists the ones of the last 24 hours,
// newest first, with the notice text as recorded.
func TestStatusCollectsRecentRejections(t *testing.T) {
	db := newWork(t)
	now := time.Date(2026, 12, 4, 10, 0, 0, 0, time.UTC)
	for _, r := range []struct {
		subject string
		at      time.Time
	}{
		{"old.json", now.Add(-25 * time.Hour)},
		{"first.json", now.Add(-5 * time.Hour)},
		{"second.json", now.Add(-1 * time.Hour)},
	} {
		exec(t, db, `INSERT INTO notify_queue (kind, req_id, subject, message, created_at) VALUES ('intake_rejected', NULL, ?, ?, ?)`,
			r.subject, "草稿 "+r.subject+" 被拒绝：缺少验收标准\n第二行细节", at(r.at))
	}
	exec(t, db, `INSERT INTO notify_queue (kind, req_id, subject, message, created_at) VALUES ('cancelled', NULL, 'R9', 'x', ?)`, at(now))

	st, err := Collect(context.Background(), db, now, time.UTC)
	if err != nil {
		t.Fatal(err)
	}
	if len(st.Rejections) != 2 || st.Rejections[0].Subject != "second.json" || st.Rejections[1].Subject != "first.json" {
		t.Fatalf("rejections = %+v, want second.json then first.json", st.Rejections)
	}
	if got := st.Rejections[0].Message; !strings.Contains(got, "缺少验收标准") || strings.Contains(got, "第二行细节") {
		t.Errorf("message %q must be the first line of the notice", got)
	}
}
