package meter

import (
	"testing"
	"time"
)

// realRateLimitInfo is a rate_limit_event.rate_limit_info of a real coder run
// (stdout.log, ids and session removed): the top level names the window that
// triggered the event, unifiedWindows carries both windows, and the overage
// fields describe the extra-usage credits.
const realRateLimitInfo = `{"status":"allowed","resetsAt":1797393000,"rateLimitType":"five_hour","overageStatus":"rejected","overageDisabledReason":"out_of_credits","isUsingOverage":false,"unifiedWindows":{"five_hour":{"utilization":0.29,"resetsAt":1797393000,"status":"allowed"},"seven_day":{"utilization":0.15,"resetsAt":1797908400,"status":"allowed"}},"usageScopes":{"others":{"264d05e766ec":{"utilization":0.06,"resets_at":1797908400,"at_limit":false}}}}`

// test:quota-parse-real-event (D-515 2)
func TestQuotaParseRealEvent(t *testing.T) {
	info, err := ParseClaudeRateLimitInfo([]byte(realRateLimitInfo))
	if err != nil {
		t.Fatal(err)
	}
	if info.RateLimitType != "five_hour" || info.Status != "allowed" || info.ResetsAt != 1797393000 {
		t.Fatalf("top level = %+v", info)
	}
	if info.OverageStatus != "rejected" || info.OverageDisabledReason != "out_of_credits" || info.IsUsingOverage {
		t.Fatalf("overage = %+v", info)
	}
	if w := info.UnifiedWindows["seven_day"]; w.Utilization != 0.15 || w.ResetsAt != 1797908400 || w.Status != "allowed" {
		t.Fatalf("seven_day = %+v", w)
	}
}

// test:quota-ingest-both-windows (D-515 2, 3): one event updates both windows
// and hands each, with status and the overage state, to the sink.
func TestQuotaIngestBothWindows(t *testing.T) {
	s := NewStore()
	var got []ModelWindow
	s.SetModelSink(func(w ModelWindow) { got = append(got, w) })
	info, _ := ParseClaudeRateLimitInfo([]byte(realRateLimitInfo))
	s.IngestClaude("default", info, t0())

	ws := s.ModelWindows()
	if len(ws) != 2 || len(got) != 2 {
		t.Fatalf("windows %d, sunk %d", len(ws), len(got))
	}
	w5, w7 := ws[0], ws[1]
	if w5.Window != "5h" || w5.UsedPct != 29 || w5.ResetsAt.Unix() != 1797393000 || w5.Status != "allowed" || !w5.MeasuredAt.Equal(t0()) {
		t.Fatalf("5h = %+v", w5)
	}
	if w7.Window != "7d" || w7.UsedPct != 15 || w7.ResetsAt.Unix() != 1797908400 {
		t.Fatalf("7d = %+v", w7)
	}
	if w5.OverageStatus != "rejected" || w5.OverageReason != "out_of_credits" || w5.UsingOverage {
		t.Fatalf("overage = %+v", w5)
	}
	if w5.Harness != "claude" || w5.Account != "default" {
		t.Fatalf("identity = %+v", w5)
	}
}

// test:quota-restore-after-restart (D-515 3): restored windows answer Get with
// their original measurement time, never replace a newer live reading, and are
// not sunk again.
func TestQuotaRestoreAfterRestart(t *testing.T) {
	s := NewStore()
	var sunk int
	s.SetModelSink(func(ModelWindow) { sunk++ })
	old := ModelWindow{Harness: "claude", Account: "default", Window: "5h", UsedPct: 41,
		ResetsAt: t0().Add(time.Hour), MeasuredAt: t0(), Status: "allowed"}
	s.RestoreModel([]ModelWindow{old})
	r, ok := s.Get("model/claude/default/5h")
	if !ok || r.Used != 41 || r.Capacity != 100 || !r.MeasuredAt.Equal(t0()) || !r.ResetsAt.Equal(old.ResetsAt) {
		t.Fatalf("restored reading = %+v ok=%v", r, ok)
	}
	if w := s.ModelWindows(); len(w) != 1 || w[0].UsedPct != 41 {
		t.Fatalf("windows = %+v", w)
	}
	fresh := ClaudeRateLimitInfo{UnifiedWindows: map[string]ClaudeWindow{"five_hour": {Utilization: 0.5}}}
	s.IngestClaude("default", fresh, t0().Add(time.Minute))
	older := old
	older.UsedPct, older.MeasuredAt = 10, t0().Add(-time.Hour)
	s.RestoreModel([]ModelWindow{older})
	if w := s.ModelWindows(); w[0].UsedPct != 50 {
		t.Fatalf("an older restore replaced the live reading: %+v", w)
	}
	if sunk != 1 {
		t.Fatalf("sunk %d times, want only the live event", sunk)
	}
}

// A zero ModelFloorPct keeps the registry floor of 10; a set one replaces it.
func TestModelFloorPctOverridesDefault(t *testing.T) {
	c := DefaultConfig()
	if k, _ := c.Resolve("model/claude/a/5h"); k.Floor.Pct != 10 {
		t.Fatalf("default floor = %d, want 10", k.Floor.Pct)
	}
	c.ModelFloorPct = 5
	if k, _ := c.Resolve("model/claude/a/5h"); k.Floor.Pct != 5 || k.Warn.Pct != 30 {
		t.Fatalf("floor/warn = %d/%d, want 5/30", k.Floor.Pct, k.Warn.Pct)
	}
}
