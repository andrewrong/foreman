package history

import (
	"context"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/resource/meter"
	"github.com/andrewrong/foreman/internal/store/sqlite"
)

// test:quota-persist-reload (D-515 3): a window saved through the store's sink
// is loaded back by a new Store over the same work.db, as after a restart.
func TestQuotaPersistReload(t *testing.T) {
	ctx := context.Background()
	clk := clock.NewFake(time.Unix(1_800_000_000, 0))
	dir := t.TempDir()
	st, err := sqlite.Open(ctx, dir, clk)
	if err != nil {
		t.Fatal(err)
	}
	q := NewQuota(st.Work)
	live := meter.NewStore()
	live.SetModelSink(func(w meter.ModelWindow) {
		if err := q.Save(ctx, w); err != nil {
			t.Fatal(err)
		}
	})
	info, _ := meter.ParseClaudeRateLimitInfo([]byte(`{"status":"allowed","rateLimitType":"five_hour","overageStatus":"rejected","overageDisabledReason":"out_of_credits","isUsingOverage":false,"unifiedWindows":{"five_hour":{"utilization":0.29,"resetsAt":1800003000,"status":"allowed"},"seven_day":{"utilization":0.15,"resetsAt":1800500000,"status":"allowed_warning"}}}`))
	live.IngestClaude("default", info, clk.Now())
	later := meter.ClaudeRateLimitInfo{UnifiedWindows: map[string]meter.ClaudeWindow{"five_hour": {Utilization: 0.33, ResetsAt: 1800003000}}}
	live.IngestClaude("default", later, clk.Now().Add(time.Minute)) // upsert, not a second row
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}

	st2, err := sqlite.Open(ctx, dir, clk)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st2.Close() })
	ws, err := NewQuota(st2.Work).Load(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(ws) != 2 {
		t.Fatalf("loaded %+v", ws)
	}
	w5, w7 := ws[0], ws[1]
	if w5.Window != "5h" || w5.UsedPct != 33 || !w5.MeasuredAt.Equal(clk.Now().Add(time.Minute)) || w5.ResetsAt.Unix() != 1800003000 {
		t.Fatalf("5h = %+v", w5)
	}
	if w7.Window != "7d" || w7.UsedPct != 15 || w7.Status != "allowed_warning" || w7.OverageStatus != "rejected" || w7.OverageReason != "out_of_credits" {
		t.Fatalf("7d = %+v", w7)
	}
	fresh := meter.NewStore()
	fresh.RestoreModel(ws)
	if r, ok := fresh.Get("model/claude/default/7d"); !ok || r.Used != 15 {
		t.Fatalf("restored store: %+v %v", r, ok)
	}
}

// test:quota-save-new-window-wins (D-521): a window with a later reset time
// replaces the stored row even when its measured_at is older, as happens when
// readings from several windows arrive out of order.
func TestQuotaSaveNewWindowWins(t *testing.T) {
	ctx := context.Background()
	clk := clock.NewFake(time.Unix(1_800_000_000, 0))
	st, err := sqlite.Open(ctx, t.TempDir(), clk)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	q := NewQuota(st.Work)
	at := clk.Now()
	old := meter.ModelWindow{Harness: "claude", Account: "default", Window: "5h", UsedPct: 90, ResetsAt: at.Add(time.Hour), MeasuredAt: at.Add(time.Minute), Status: "allowed"}
	next := meter.ModelWindow{Harness: "claude", Account: "default", Window: "5h", UsedPct: 3, ResetsAt: at.Add(6 * time.Hour), MeasuredAt: at, Status: "allowed"}
	for _, w := range []meter.ModelWindow{old, next} {
		if err := q.Save(ctx, w); err != nil {
			t.Fatal(err)
		}
	}
	ws, err := q.Load(ctx)
	if err != nil || len(ws) != 1 || ws[0].UsedPct != 3 {
		t.Fatalf("loaded %+v err=%v", ws, err)
	}
}
