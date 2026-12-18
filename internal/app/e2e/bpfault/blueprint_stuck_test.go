package bpfault

import (
	"context"
	"runtime"
	"strings"
	"testing"
	"time"

	. "github.com/andrewrong/foreman/internal/app/e2e/kit"
	"github.com/andrewrong/foreman/internal/config/schema"
)

// stuckState puts R-m1 into a queued state that decide refuses on every tick:
// a repair session with no repair round behind it.
const stuckState = `UPDATE requirements SET bp = json_remove(json_set(bp, '$.state', 'queued', '$.next_session', 'repair',
	'$.repair_rounds', 0, '$.session_ids', json('["R-m1-s1"]')), '$.due_at', '$.stuck') WHERE id = 'R-m1'`

// D-509: a requirement that fails with the same decide error on two ticks in a
// row leaves a note in the development window's mailbox and an owner notice on
// Telegram, once; the count shows in bp.stuck (foreman status). A changed error
// alerts again.
func TestBlueprintStuckAlertsOnceAndDedups(t *testing.T) {
	t.Parallel()
	a, _, _, clk, cfg := RetryWorldFull(t)
	tg := NewFakeTelegram(t, clk)
	tg.Configure(t, &cfg)
	cfg.NotifyLive = func() schema.Notify { return schema.Notify{ChatID: tg.Chat} }
	n, _, err := a.SetupNotify(cfg)
	if err != nil || n == nil {
		t.Fatalf("notification is off: %v", err)
	}
	ctx := context.Background()
	clk.Advance(5 * time.Second)
	if _, err := a.Sched.Tick(ctx); err != nil { // drafted -> queued
		t.Fatal(err)
	}
	SqlExec(t, a, stuckState)
	tick := func() {
		t.Helper()
		clk.Advance(5 * time.Second)
		if _, err := a.Sched.Tick(ctx); err == nil || !strings.Contains(err.Error(), "cannot start a repair session") {
			t.Fatalf("tick error = %v, want the decide error", err)
		}
		errc := make(chan error, 1)
		go func() { _, err := n.Pump().Tick(ctx); errc <- err }()
		for done := false; !done; {
			select {
			case err := <-errc:
				if err != nil {
					t.Fatalf("pump tick: %v", err)
				}
				done = true
			default:
				clk.AdvanceToNext(2 * time.Second)
				runtime.Gosched()
			}
		}
	}
	tick()
	if len(tg.Sent()) != 0 {
		t.Fatalf("the first failure alerted: %v", tg.Sent())
	}
	for range 4 {
		tick()
	}
	var notes int
	var text string
	Query(t, a, `SELECT COUNT(*), COALESCE(MAX(text), '') FROM main_notes`, &notes, &text)
	if notes != 1 || !strings.Contains(text, "R-m1") || !strings.Contains(text, "连续 2 次") || !strings.Contains(text, "cannot start a repair session (rounds 0, sessions 1)") {
		t.Errorf("main notes %d, text %q", notes, text)
	}
	owner := 0
	for _, m := range tg.Sent() {
		if strings.Contains(m.Text, "R-m1 卡住") && strings.Contains(m.Text, "cannot start a repair session") {
			owner++
		}
	}
	if owner != 1 || len(tg.Sent()) != 1 {
		t.Errorf("%d owner notices of %d messages, want 1 of 1: %v", owner, len(tg.Sent()), tg.Sent())
	}
	if c := BpField(t, a, "$.stuck.count"); c != "5" {
		t.Errorf("bp.stuck.count = %q, want 5", c)
	}

	// The error changes: the count starts over and the alert is due again at 2.
	SqlExec(t, a, `UPDATE requirements SET bp = json_set(bp, '$.next_session', 'bogus') WHERE id = 'R-m1'`)
	for range 2 {
		clk.Advance(5 * time.Second)
		_, _ = a.Sched.Tick(ctx)
	}
	Query(t, a, `SELECT COUNT(*) FROM main_notes`, &notes)
	if notes != 2 {
		t.Errorf("%d main notes after the error changed, want 2", notes)
	}
}
