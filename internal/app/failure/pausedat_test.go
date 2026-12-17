package failure

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/store/sqlite"
)

// test:breaker-reports-pause-end (D-504): the timed usage-limit pause exposes
// its end for the web usage card, and nothing once it has passed or when a
// trip (not a pause) halts dispatch.
func TestBreakerReportsPauseEnd(t *testing.T) {
	clk := clock.NewFake(time.Date(2026, 12, 1, 2, 0, 0, 0, time.UTC))
	stores, err := sqlite.Open(context.Background(), filepath.Join(t.TempDir(), "db"), clk)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { stores.Close() })
	b := NewBreaker(stores.Global, clk, nil, "v", "c")
	if !b.PausedUntil().IsZero() {
		t.Fatal("fresh breaker reports a pause")
	}
	end := clk.Now().Add(time.Hour)
	b.Pause(end, "额度用完")
	if !b.PausedUntil().Equal(end) {
		t.Errorf("PausedUntil %v, want %v", b.PausedUntil(), end)
	}
	clk.Advance(2 * time.Hour)
	if !b.PausedUntil().IsZero() {
		t.Errorf("elapsed pause still reported: %v", b.PausedUntil())
	}
	// The real producer: a usage-limit hit pauses until the reset plus a minute.
	q := &Quota{B: b, Clock: clk, Fallback: 30 * time.Minute, Send: func(context.Context, string) error { return nil }}
	reset := clk.Now().Add(45 * time.Minute)
	q.Hit(context.Background(), reset)
	q.Wait()
	if got := b.PausedUntil(); !got.Equal(reset.Add(time.Minute)) {
		t.Errorf("after a usage-limit hit PausedUntil %v, want %v", got, reset.Add(time.Minute))
	}
}
