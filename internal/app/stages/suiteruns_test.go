package stages

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/store/sqlite"
)

func TestSuiteRecordsExpireAndFollowConfig(t *testing.T) {
	ctx := context.Background()
	clk := clock.NewFake(time.Unix(1_800_000_000, 0))
	home := t.TempDir()
	st, err := sqlite.Open(ctx, filepath.Join(home, "db"), clk)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	runs := NewSuiteRuns(st.Global, home, "p", clk, nil, "config-a")
	passed := func(r *SuiteRuns, tree string) string { by, _ := r.Passed(ctx, tree, "k"); return by }

	runs.Record(ctx, "t1", "k", "r1")
	runs.Record(ctx, "t2", "k", "r2")
	if by := passed(runs, "t1"); !strings.Contains(by, "run r1") {
		t.Fatalf("recorded pass not found: %q", by)
	}
	if by := passed(NewSuiteRuns(st.Global, home, "p", clk, nil, "config-b"), "t1"); by != "" {
		t.Errorf("reused across a config change: %q", by)
	}
	if by := passed(NewSuiteRuns(st.Global, home, "q", clk, nil, "config-a"), "t1"); by != "" {
		t.Errorf("reused across projects: %q", by)
	}
	runs.Forget(ctx, "t1")
	if passed(runs, "t1") != "" || passed(runs, "t2") == "" {
		t.Error("forget must drop one tree's passes and no other's")
	}
	clk.AdvanceWhenBlocked(0, 24*time.Hour-time.Second)
	if passed(runs, "t2") == "" {
		t.Error("a pass younger than a day must count")
	}
	clk.AdvanceWhenBlocked(0, time.Second)
	if by := passed(runs, "t2"); by != "" {
		t.Errorf("a day-old pass still counts: %q", by)
	}
}

func TestSuiteSlotOnePerHost(t *testing.T) {
	home := t.TempDir()
	clk := clock.NewFake(time.Unix(1_800_000_000, 0))
	// Two projects of one foreman home share the slot.
	first := NewSuiteRuns(nil, home, "p", clk, nil, "")
	second := NewSuiteRuns(nil, home, "q", clk, nil, "")
	release, err := first.Slot(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	got := make(chan func(), 1)
	go func() {
		r, err := second.Slot(context.Background())
		if err != nil {
			t.Error(err)
		}
		got <- r
	}()
	clk.AdvanceWhenBlocked(1, time.Hour) // however long it waits, it only waits
	select {
	case <-got:
		t.Fatal("two whole suites at once")
	default:
	}
	clk.AdvanceWhenBlocked(1, 0) // it is waiting again
	release()
	clk.AdvanceWhenBlocked(1, time.Minute)
	(<-got)()
}
