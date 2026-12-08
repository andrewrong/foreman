package audit

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/store/sqlite"
)

func open(t *testing.T) (*Store, *clock.Fake) {
	t.Helper()
	clk := clock.NewFake(time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC))
	s, err := sqlite.Open(context.Background(), t.TempDir(), clk)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return New(s.Work), clk
}

// The migration creates prod_audit and a recorded entry reads back exactly,
// oldest first, filtered by project and --since.
func TestAuditStoreRoundTrip(t *testing.T) {
	st, clk := open(t)
	ctx := context.Background()
	t0 := clk.Now()
	rows := []Entry{
		{TS: t0, Caller: "run:r1", Project: "demo", Tool: "log", Target: "api", ArgsDigest: "tail=10", Access: "-", Rows: 10, Truncated: true, Redactions: 2, DurationMS: 7, Result: "ok"},
		{TS: t0.Add(time.Hour), Caller: "window:ann", Project: "demo", Tool: "sql", Target: "pg", ArgsDigest: "select 1", Access: "rw", Result: "denied", Reason: "no-window"},
		{TS: t0.Add(2 * time.Hour), Caller: "run:r1", Project: "other", Tool: "list", Result: "ok"},
	}
	for _, e := range rows {
		if err := st.Record(ctx, e); err != nil {
			t.Fatal(err)
		}
	}
	got, err := st.List(ctx, "demo", time.Time{})
	if err != nil || len(got) != 2 {
		t.Fatalf("List = %+v, %v", got, err)
	}
	if got[0] != rows[0] || got[1] != rows[1] {
		t.Errorf("round trip changed rows:\n got %+v\nwant %+v", got, rows[:2])
	}
	since, err := st.List(ctx, "demo", t0.Add(30*time.Minute))
	if err != nil || len(since) != 1 || since[0].Caller != "window:ann" {
		t.Errorf("since filter = %+v, %v", since, err)
	}
}

// SQL text is stored redacted by the caller and cut to 2 KiB, with the sha256
// of the full text kept.
func TestSQLDigest(t *testing.T) {
	long := "select '" + strings.Repeat("x", 5000) + "'"
	d := SQLDigest(long)
	sum := sha256.Sum256([]byte(long))
	if !strings.Contains(d, "sha256="+hex.EncodeToString(sum[:])) {
		t.Errorf("digest lacks the full-text hash: %.80s", d)
	}
	if len(d) > MaxSQLText+100 || !strings.HasPrefix(d, long[:MaxSQLText]) {
		t.Errorf("digest length %d, want the first %d bytes then the hash", len(d), MaxSQLText)
	}
	if short := SQLDigest("select 1"); !strings.HasPrefix(short, "select 1") {
		t.Errorf("short statement = %q", short)
	}
}
