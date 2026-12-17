package server

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
)

// test:status-reports-token-usage (D-504): /v1/status carries today's token
// total over every run started today and the five heaviest requirements, and
// the quota pause end when the daemon reports one.
func TestStatusReportsTokenUsage(t *testing.T) {
	db := newWork(t)
	loc := time.FixedZone("x", 8*3600)
	now := time.Date(2026, 11, 28, 10, 0, 0, 0, loc)
	addReq(t, db, "R1", "heavy one", "submitted", "none", 0)
	addReq(t, db, "R2", "light one", "submitted", "none", 0)
	today := time.Date(2026, 11, 28, 1, 0, 0, 0, loc)
	addRun(t, db, "a", "R1", "coder", "ended", today, `{"input_tokens":1000,"output_tokens":500,"cache_read_tokens":99999}`)
	addRun(t, db, "b", "R1", "coder", "ended", today.Add(time.Hour), `{"input_tokens":200,"output_tokens":100,"cost_usd":1.5}`)
	addRun(t, db, "c", "R2", "coder", "ended", today.Add(2*time.Hour), `{"input_tokens":10,"output_tokens":5}`)
	addRun(t, db, "d", "R2", "coder", "ended", time.Date(2026, 11, 27, 23, 0, 0, 0, loc), `{"input_tokens":7777,"output_tokens":1}`) // yesterday
	addRun(t, db, "e", "R2", "coder", "running", now, nil)                                                                           // no usage yet
	until := now.Add(90 * time.Minute)

	st, err := Source{Work: db, Clock: clock.NewFake(now), Home: t.TempDir(), Loc: loc, QuotaPause: func() time.Time { return until }}.Snapshot(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	tk := st.Tokens
	if tk.TodayTokens != 1815 || tk.TodayRuns != 3 {
		t.Errorf("today: %+v, want 1815 tokens over 3 runs", tk)
	}
	if len(tk.Top) != 2 || tk.Top[0].ReqID != "R1" || tk.Top[0].Tokens != 1800 || tk.Top[0].Runs != 2 || tk.Top[0].Title != "heavy one" || tk.Top[1].ReqID != "R2" || tk.Top[1].Tokens != 15 {
		t.Errorf("top: %+v", tk.Top)
	}
	if st.QuotaPauseUntil == nil || !st.QuotaPauseUntil.Equal(until) {
		t.Errorf("quota_pause_until %v, want %v", st.QuotaPauseUntil, until)
	}
	raw, _ := json.Marshal(st)
	var m map[string]any
	_ = json.Unmarshal(raw, &m)
	if _, ok := m["tokens"].(map[string]any)["top"].([]any); !ok {
		t.Errorf("tokens.top must serialize as a list: %s", raw)
	}

	empty, err := Source{Work: newWork(t), Clock: clock.NewFake(now), Home: t.TempDir(), Loc: loc}.Snapshot(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if empty.Tokens.Top == nil || empty.QuotaPauseUntil != nil {
		t.Errorf("empty world: top %v pause %v, want [] and none", empty.Tokens.Top, empty.QuotaPauseUntil)
	}
}
