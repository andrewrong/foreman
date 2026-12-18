package claude

import (
	"strings"
	"testing"
	"time"
)

// Real rate_limit_event lines of a coder run, ids removed (written_at is the
// time claude wrote the line).
const (
	rlOld = `{"type":"rate_limit_event","rate_limit_info":{"status":"allowed","resetsAt":1797393000,"rateLimitType":"five_hour","overageStatus":"rejected","overageDisabledReason":"out_of_credits","isUsingOverage":false,"unifiedWindows":{"five_hour":{"utilization":0.29,"resetsAt":1797393000,"status":"allowed"},"seven_day":{"utilization":0.15,"resetsAt":1797908400,"status":"allowed"}}},"written_at":"2026-12-16T01:36:48.632Z"}`
	rlNew = `{"type":"rate_limit_event","rate_limit_info":{"status":"allowed","resetsAt":1797393000,"rateLimitType":"five_hour","overageStatus":"rejected","overageDisabledReason":"out_of_credits","isUsingOverage":false,"unifiedWindows":{"five_hour":{"utilization":0.31,"resetsAt":1797393000,"status":"allowed"},"seven_day":{"utilization":0.16,"resetsAt":1797908400,"status":"allowed"}}},"written_at":"2026-12-16T02:10:00.000Z"}`
)

// test:quota-last-rate-limit (D-515 2): the newest rate_limit_event of a
// stdout.log is found even behind a megabyte of other events, with the time
// claude wrote it; a log without one reports none.
func TestQuotaLastRateLimit(t *testing.T) {
	big := `{"type":"assistant","message":{"content":[{"type":"text","text":"` + strings.Repeat("x", 1<<20) + `"}]}}`
	dir := runDirWith(t, rlOld+"\n"+big+"\n"+rlNew+"\n"+big+"\n"+`{"type":"assistant","mess`)
	info, at, ok, err := LastRateLimit(dir)
	if err != nil || !ok {
		t.Fatalf("ok=%v err=%v", ok, err)
	}
	if got := info.UnifiedWindows["five_hour"].Utilization; got != 0.31 {
		t.Fatalf("five_hour = %v, want the newest event", got)
	}
	if want := time.Date(2026, 12, 16, 2, 10, 0, 0, time.UTC); !at.Equal(want) {
		t.Fatalf("at = %v, want %v", at, want)
	}
	if _, _, ok, err := LastRateLimit(runDirWith(t, big+"\n")); ok || err != nil {
		t.Fatalf("no event: ok=%v err=%v", ok, err)
	}
	if _, _, ok, err := LastRateLimit(t.TempDir()); ok || err != nil {
		t.Fatalf("no stdout.log: ok=%v err=%v", ok, err)
	}
}
