package retry

import (
	"context"
	"strings"
	"testing"
	"time"

	. "github.com/andrewrong/foreman/internal/app/e2e/kit"
	"github.com/andrewrong/foreman/internal/config/schema"
)

// test:handoff-escalation-tick (D-454 3, 5): the daemon's stall tick turns a
// hand-off that sat with a window for the configured time into one owner line,
// once, and `foreman status` counts the ledger by class.
func TestHandoffEscalationTick(t *testing.T) {
	t.Parallel()
	a, _, step, clk, cfg := RetryWorldFull(t)
	step("handed_off", 200)
	cfg.Notify.HandoffEscalateAfter = schema.Duration(2 * time.Hour)
	owner := func() (n int, msg string) {
		Query(t, a, `SELECT count(*), COALESCE(max(message), '') FROM notify_queue WHERE kind = 'outcome_handoff' AND message LIKE '%已转人工%'`, &n, &msg)
		return
	}
	clk.Advance(time.Hour)
	a.TickStalls(context.Background(), cfg)
	if n, _ := owner(); n != 0 {
		t.Fatalf("the owner was escalated after 1h: %d lines", n)
	}
	clk.Advance(time.Hour + time.Minute)
	a.TickStalls(context.Background(), cfg)
	a.TickStalls(context.Background(), cfg) // once per hand-off
	if n, msg := owner(); n != 1 || !strings.Contains(msg, "R-m1") {
		t.Fatalf("escalation lines %d: %q", n, msg)
	}
	if got := strings.Join(a.HealthLines(), "\n"); !strings.Contains(got, "交接 1 次") || !strings.Contains(got, "需求窗口 1") || !strings.Contains(got, "已升级给你 1") {
		t.Fatalf("status lines %q", got)
	}
}
