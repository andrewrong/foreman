package sched

import (
	"context"
	"database/sql"
	"testing"
	"time"
)

// test:quota-scarce-lets-only-p0-p1-start (D-210): while the quota is scarce a
// P2 step stays queued and a P1 step of the same project starts.
func TestQuotaScarceLetsOnlyP0P1Start(t *testing.T) {
	s, home := multiEnv(t, newTestProject().project("a"))
	for _, id := range []string{"R-a-1", "R-a-2"} {
		putInbox(t, home, id+".json", inboxDraft(id, "s"))
	}
	if handled, err := s.Drafts().Inbox(context.Background()); err != nil || !handled {
		t.Fatalf("inbox = %v, %v", handled, err)
	}
	err := s.d.DB.Write(context.Background(), func(tx *sql.Tx) error {
		_, err := tx.Exec(`UPDATE requirements SET priority = 'P1' WHERE id = 'R-a-2'`)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	s.d.Scarce = func() bool { return true }
	s.d.Clock.(interface{ Advance(time.Duration) }).Advance(time.Second)
	if _, err := s.Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	if st, _ := stepRowOf(t, s, "R-a-1/S1"); st != "queued" {
		t.Errorf("the P2 step is %s while scarce, want queued", st)
	}
	if st, _ := stepRowOf(t, s, "R-a-2/S1"); st == "queued" {
		t.Errorf("the P1 step is still queued while scarce, want started")
	}
}
