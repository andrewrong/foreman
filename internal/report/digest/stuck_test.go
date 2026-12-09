package digest

import (
	"context"
	"database/sql"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/pipeline/state"
	"github.com/andrewrong/foreman/internal/report/livetrack"
	"github.com/andrewrong/foreman/internal/spec/model"
	"github.com/andrewrong/foreman/internal/store/sqlite"
)

// seedReq stores a submitted requirement with the sanctioned writer (C-01).
func seedReq(t *testing.T, db *sqlite.DB, id, title string, hold model.Hold) {
	t.Helper()
	req := model.Requirement{ID: id, Kind: model.KindFeature, Source: model.SourceOwner, Priority: model.P2, Flow: model.FlowBlueprint,
		SpecVersion: 1, Branch: "foreman/x", Hold: hold, Status: model.StatusSubmitted, Size: model.SizeS, Spec: model.Spec{Title: title}}
	if err := state.InsertRequirement(context.Background(), db, req); err != nil {
		t.Fatal(err)
	}
}

// TestLiveStuckHandoffSource: the stuck Telegram of D-331 6 comes from the
// hand-off state (hold=foreman, an open H5/H7 ask), measured from when it was
// entered, not from the digest's 3-day Stalled list: it fires at 24h and not at
// 23h, never for a resumed requirement, and a new hand-off is a new episode.
func TestLiveStuckHandoffSource(t *testing.T) {
	r := newRig(t, "")
	tr := &livetrack.Tracker{DB: r.st.Work, Clock: r.clk}
	var sent []string
	run := &livetrack.Runner{Tracker: tr, StuckAfter: 24 * time.Hour, Stuck: r.d.Stuck,
		Send: func(_ context.Context, s string) error { sent = append(sent, s); return nil }}
	exec := func(q string, args ...any) {
		t.Helper()
		if err := r.st.Work.Write(context.Background(), func(tx *sql.Tx) error { _, err := tx.Exec(q, args...); return err }); err != nil {
			t.Fatal(err)
		}
	}
	at := func(ago time.Duration) string { return r.clk.Now().Add(-ago).UTC().Format(timeLayout) }
	req := func(id, title string, hold model.Hold) { seedReq(t, r.st.Work, id, title, hold) }
	ask := func(id, req, h, status string, ago time.Duration) {
		exec(`INSERT INTO asks (id, req_id, h_item, subject, what, changes, checked, options, recommended, status, sent_at, deadline)
			VALUES (?, ?, ?, ?, 'w', 'c', 'k', '["a","b"]', 'a', ?, ?, ?)`, id, req, h, req, status, at(ago), at(-72*time.Hour))
	}
	req("R-demo-1", "held for a foreman fix", model.HoldForeman)
	ask("Q-demo-1", "R-demo-1", "H5", "answered", 24*time.Hour-time.Minute) // the hand-off, 23h59 ago
	req("R-demo-2", "running fine", model.HoldNone)
	ask("Q-demo-2", "R-demo-2", "H1", "answered", 30*time.Hour) // old activity, but no hand-off
	req("R-demo-3", "owner waits on a technical hold", model.HoldNone)
	ask("Q-demo-3", "R-demo-3", "H7", "open", 25*time.Hour)
	tick := func() {
		t.Helper()
		if err := run.Tick(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	tick() // R-demo-3 is 25h in, R-demo-1 is 23h59 in
	if len(sent) != 1 || !strings.Contains(sent[0], "R-demo-3 「owner waits on a technical hold」") ||
		strings.Contains(sent[0], "R-demo-1") || strings.Contains(sent[0], "R-demo-2") {
		t.Fatalf("23h59: want only R-demo-3, got %q", sent)
	}
	r.clk.Advance(time.Minute) // R-demo-1 reaches 24h
	tick()
	if len(sent) != 2 || !strings.Contains(sent[1], "R-demo-1 「held for a foreman fix」") || strings.Contains(sent[1], "R-demo-3") {
		t.Fatalf("24h: want R-demo-1 once, got %q", sent)
	}
	tick()
	if len(sent) != 2 {
		t.Fatalf("a second tick of the same episode sent again: %q", sent)
	}
	exec(`UPDATE asks SET status = 'answered' WHERE id = 'Q-demo-3'`) // R-demo-3 resumed
	r.clk.Advance(48 * time.Hour)
	tick()
	if len(sent) != 2 {
		t.Fatalf("a resumed requirement escalated: %q", sent)
	}
	ask("Q-demo-4", "R-demo-3", "H5", "open", 25*time.Hour) // handed off again
	tick()
	if len(sent) != 3 || !strings.Contains(sent[2], "R-demo-3") {
		t.Fatalf("a new hand-off is a new episode, got %q", sent)
	}
}
