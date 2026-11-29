package sched

import (
	"context"
	"testing"
)

// A step the Gate made wait (S03) returns to queued on lease_granted (S12) as
// soon as the Gate has capacity, without sitting until the quota deadline
// (S13). The clock never moves in this test.
func TestLeaseWaitWakesWhenSlotFrees(t *testing.T) {
	ctx := context.Background()
	tp := newTestProject()
	s, home := multiEnv(t, tp.project("p"))
	putInbox(t, home, "a.json", inboxDraft("R-p-1", "s"))
	putInbox(t, home, "b.json", inboxDraft("R-p-2", "s"))
	if _, err := s.Drafts().Inbox(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Tick(ctx); err != nil {
		t.Fatal(err)
	}
	if st, _ := stepRowOf(t, s, "R-p-1/S1"); st != "running" {
		t.Fatalf("first step is %s, want running", st)
	}
	if st, reason := stepRowOf(t, s, "R-p-2/S1"); st != "waiting" || reason != "quota" {
		t.Fatalf("second step is %s(%s), want waiting(quota): the only slot is taken", st, reason)
	}
	// A tick while the slot is still taken leaves it waiting.
	if _, err := s.Tick(ctx); err != nil {
		t.Fatal(err)
	}
	if st, _ := stepRowOf(t, s, "R-p-2/S1"); st != "waiting" {
		t.Fatalf("second step is %s while the slot is busy, want waiting", st)
	}

	// The first Run ends: its lease goes back.
	if err := s.settle(ctx, s.takeLease("R-p-1/S1")); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Tick(ctx); err != nil {
		t.Fatal(err)
	}
	if st, reason := stepRowOf(t, s, "R-p-2/S1"); st != "running" {
		t.Errorf("second step is %s(%s) after the slot freed, want running", st, reason)
	}
}
