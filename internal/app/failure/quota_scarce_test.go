package failure

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/store/sqlite"
)

// test:usage-limit-backs-off-and-turns-scarce (D-210): after a pause the quota
// counts as scarce for ScarceFor; a limit with no reset time that comes back
// inside that window pauses twice as long, up to six hours; one that comes
// after the window starts over at the fallback; one that names a reset time is
// believed and does not back off.
func TestUsageLimitBacksOffAndTurnsScarce(t *testing.T) {
	clk := clock.NewFake(time.Date(2026, 12, 1, 2, 0, 0, 0, time.UTC))
	stores, err := sqlite.Open(context.Background(), filepath.Join(t.TempDir(), "db"), clk)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { stores.Close() })
	b := NewBreaker(stores.Global, clk, nil, "v", "c")
	q := &Quota{B: b, Clock: clk, Fallback: 30 * time.Minute, ScarceFor: time.Hour}
	ctx := context.Background()
	// pauseOf hits with no reset time and returns how long dispatch stays held.
	pauseOf := func() time.Duration {
		t.Helper()
		start := clk.Now()
		q.Hit(ctx, time.Time{})
		var d time.Duration
		for b.Halted() && d < 24*time.Hour {
			clk.Advance(time.Minute)
			d = clk.Now().Sub(start)
		}
		return d
	}
	if q.Scarce() {
		t.Fatal("scarce before any limit")
	}
	if d := pauseOf(); d != 31*time.Minute {
		t.Errorf("first pause %v, want the fallback 30m plus the margin", d)
	}
	if !q.Scarce() {
		t.Error("not scarce right after the pause")
	}
	if d := pauseOf(); d != 61*time.Minute { // came back inside the window: doubled
		t.Errorf("second pause %v, want 1h1m", d)
	}
	if d := pauseOf(); d != 121*time.Minute {
		t.Errorf("third pause %v, want 2h1m", d)
	}
	for i := 0; i < 6; i++ {
		pauseOf()
	}
	if d := pauseOf(); d != 6*time.Hour+time.Minute {
		t.Errorf("pause %v after many limits, want the cap of 6h plus the margin", d)
	}
	clk.Advance(61 * time.Minute) // the scarce window is over
	if q.Scarce() {
		t.Error("still scarce after the window")
	}
	if d := pauseOf(); d != 31*time.Minute {
		t.Errorf("pause %v after a quiet window, want the fallback again", d)
	}
	q.Hit(ctx, clk.Now().Add(10*time.Minute)) // a reset time is believed, not backed off
	clk.Advance(5 * time.Minute)
	if !b.Halted() {
		t.Error("the pause for a named reset ended early")
	}
	clk.Advance(7 * time.Minute)
	if b.Halted() {
		t.Error("the pause for a named reset lasted past reset plus the margin")
	}
}
