package failure

import (
	"context"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/store/sqlite"
)

// test:usage-limit-pauses-once (D-173): sessions that end on the same usage
// limit pause all dispatch until the reset (plus a minute) and send one
// Chinese notice between them; the pause lifts by the clock without
// resume-all, and a message without a time pauses for the fallback.
func TestUsageLimitPausesOnce(t *testing.T) {
	clk := clock.NewFake(time.Date(2026, 12, 1, 2, 0, 0, 0, time.UTC))
	stores, err := sqlite.Open(context.Background(), filepath.Join(t.TempDir(), "db"), clk)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { stores.Close() })
	b := NewBreaker(stores.Global, clk, nil, "v", "c")
	var mu sync.Mutex
	var sent []string
	q := &Quota{B: b, Clock: clk, Fallback: 30 * time.Minute, Send: func(_ context.Context, text string) error {
		mu.Lock()
		defer mu.Unlock()
		sent = append(sent, text)
		return nil
	}}
	kl, _ := time.LoadLocation("Asia/Kuala_Lumpur")
	reset := time.Date(2026, 12, 1, 11, 30, 0, 0, kl) // 03:30 UTC, ninety minutes away
	for i := 0; i < 5; i++ {
		q.Hit(context.Background(), reset)
	}
	q.Wait()
	if len(sent) != 1 || sent[0] != "额度用完，预计 11:30 恢复派发" {
		t.Fatalf("notices %q, want one 额度用完，预计 11:30 恢复派发", sent)
	}
	if !b.Halted() || b.Reason() == "" {
		t.Fatal("dispatch is not paused")
	}
	clk.Advance(90 * time.Minute)
	if !b.Halted() {
		t.Error("dispatch resumed at the reset second, before the margin")
	}
	clk.Advance(2 * time.Minute)
	if b.Halted() || b.Reason() != "" {
		t.Fatal("dispatch did not resume after the reset")
	}
	q.Hit(context.Background(), time.Time{}) // no time in the message: the fallback
	q.Wait()
	if len(sent) != 2 || !b.Halted() {
		t.Fatalf("second limit: %d notices, halted %v", len(sent), b.Halted())
	}
	clk.Advance(29 * time.Minute)
	if !b.Halted() {
		t.Error("the fallback pause ended early")
	}
	clk.Advance(3 * time.Minute)
	if b.Halted() {
		t.Error("the fallback pause did not end")
	}
	// A manual reset (foreman resume-all) lifts a pause too.
	q.Hit(context.Background(), clk.Now().Add(time.Hour))
	if was, err := b.Reset(context.Background()); err == nil && !was || b.Halted() {
		t.Errorf("resume-all did not lift the pause")
	}
}
