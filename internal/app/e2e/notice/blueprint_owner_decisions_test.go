package notice

import (
	"strings"
	"testing"
	"time"

	. "github.com/andrewrong/foreman/internal/app/e2e/kit"
)

// TestNotifyPushesOnlyOwnerDecisions: of the notify_queue kinds only the
// "remind" notice reaches Telegram. A hand-off (with its hand-off ask and the
// reminders D-265 used to send for it), a cancellation, a rejected inbox draft
// and a starved queue wait are for the development session: they stay recorded
// unsent, also when they were queued before the daemon (re)started (D-290);
// only the one-line outcome of D-360 for the hand-off is pushed on top.
func TestNotifyPushesOnlyOwnerDecisions(t *testing.T) {
	t.Parallel()
	r := newRemindRig(t) // R-m1 is handed off: a handoff notice row and an open H5 ask
	sqlExec(t, r.a, `INSERT INTO notify_queue (kind, req_id, subject, message, created_at) VALUES
		('cancelled', 'R-m1', 'R-m1', 'cancelled-notice-text', '2026-01-01T00:00:00.000000000Z'),
		('starved', 'R-m1', 'R-m1', 'starved-notice-text', '2026-01-01T00:00:00.000000000Z'),
		('remind', 'R-m1', 'R-m1', 'remind-notice-text', '2026-01-01T00:00:00.000000000Z'),
		('outcome_idle', 'R-m1', 'R-m1@t', 'idle-notice-text', '2026-01-01T00:00:00.000000000Z'),
		('outcome_open', NULL, '2026-01-01', 'open-list-text', '2026-01-01T00:00:00.000000000Z')`)
	sqlExec(t, r.a, `INSERT INTO notify_queue (kind, req_id, subject, message, created_at) VALUES
		('intake_rejected', NULL, 'bad.json', 'rejected-notice-text', '2026-01-01T00:00:00.000000000Z')`)
	r.pump = r.startNotify() // a restart with the rows already queued

	var sent []string
	for _, d := range []time.Duration{5 * time.Second, 2 * time.Hour, 5 * time.Hour} {
		for _, m := range r.tick(d) {
			sent = append(sent, m.Text)
		}
	}
	all := strings.Join(sent, "\n---\n")
	if !strings.Contains(all, "remind-notice-text") {
		t.Errorf("the remind notice was not pushed:\n%s", all)
	}
	if !strings.Contains(all, "idle-notice-text") {
		t.Errorf("the idle outcome line (D-362) was not pushed:\n%s", all)
	}
	if !strings.Contains(all, "open-list-text") {
		t.Errorf("the daily open list (D-363) was not pushed:\n%s", all)
	}
	// D-360: the hand-off is announced by its one-line outcome, once.
	if c := strings.Count(all, "checking 已转人工，交给"); c != 1 {
		t.Errorf("%d hand-off outcome lines pushed, want 1:\n%s", c, all)
	}
	for _, banned := range []string{"cancelled-notice-text", "starved-notice-text", "rejected-notice-text", "次提醒", "失败原因"} {
		if strings.Contains(all, banned) {
			t.Errorf("Telegram got %q, which is not an owner decision:\n%s", banned, all)
		}
	}
	var open, unsent int
	Query(t, r.a, `SELECT COUNT(*) FROM notify_queue WHERE sent_at IS NULL AND failed_at IS NULL AND kind IN ('handoff', 'cancelled', 'starved', 'intake_rejected')`, &unsent)
	if unsent != 4 {
		t.Errorf("%d informational rows still recorded unsent, want 4", unsent)
	}
	Query(t, r.a, `SELECT COUNT(*) FROM asks WHERE req_id = 'R-m1' AND status = 'open'`, &open)
	if open != 1 {
		t.Errorf("the hand-off ask must stay open for the development session, got %d open", open)
	}
}
