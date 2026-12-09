package digest

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/report/livetrack"
	"github.com/andrewrong/foreman/internal/spec/model"
)

// TestStuckCoversIdleWaitingStates: a blueprint requirement in reviewing,
// ci_wait or merging is listed with its persisted entered_at and the state, so
// the live Runner queues one idle notice past notify.idle_after; other states
// and rows without entered_at are not listed (D-362).
func TestStuckCoversIdleWaitingStates(t *testing.T) {
	r := newRig(t, "")
	exec := func(q string, args ...any) {
		t.Helper()
		if err := r.st.Work.Write(context.Background(), func(tx *sql.Tx) error { _, err := tx.Exec(q, args...); return err }); err != nil {
			t.Fatal(err)
		}
	}
	at := func(ago time.Duration) string { return r.clk.Now().Add(-ago).UTC().Format(timeLayout) }
	bp := func(id, state, entered string) {
		seedReq(t, r.st.Work, id, "title of "+id, model.HoldNone)
		exec(`UPDATE requirements SET bp = json_object('state', ?, 'entered_at', ?) WHERE id = ?`, state, entered, id)
	}
	bp("R-demo-1", "ci_wait", at(4*time.Hour))
	bp("R-demo-2", "merging", at(time.Hour))
	bp("R-demo-3", "coding", at(9*time.Hour))
	bp("R-demo-4", "reviewing", "")
	got, err := r.d.Stuck(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	byID := map[string]livetrack.Stuck{}
	for _, s := range got {
		byID[s.ID] = s
	}
	if len(byID) != 2 || byID["R-demo-1"].Idle != "ci_wait" || byID["R-demo-2"].Idle != "merging" ||
		byID["R-demo-1"].Title != "title of R-demo-1" || !byID["R-demo-1"].Since.Equal(r.clk.Now().Add(-4*time.Hour)) {
		t.Fatalf("want R-demo-1 ci_wait and R-demo-2 merging only, got %+v", got)
	}
	run := &livetrack.Runner{Tracker: &livetrack.Tracker{DB: r.st.Work, Clock: r.clk}, IdleAfter: 3 * time.Hour, Stuck: r.d.Stuck,
		Send: func(context.Context, string) error { return nil }}
	for i := 0; i < 2; i++ {
		if err := run.Tick(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	var n int
	var msg string
	if err := r.st.Work.Read(context.Background(), func(tx *sql.Tx) error {
		return tx.QueryRow(`SELECT COUNT(*), COALESCE(MAX(message), '') FROM notify_queue WHERE kind = 'outcome_idle'`).Scan(&n, &msg)
	}); err != nil {
		t.Fatal(err)
	}
	if n != 1 || msg == "" {
		t.Fatalf("want one idle row (R-demo-1 only), got %d %q", n, msg)
	}
}
