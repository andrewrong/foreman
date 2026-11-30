package sched

import (
	"context"
	"testing"
)

// A project whose Served gate is closed (onboarding privacy items failed,
// D-127) gets no dispatch; opening the gate lets the same step run.
func TestProjectServedGateHoldsDispatch(t *testing.T) {
	ctx := context.Background()
	tp := newTestProject()
	open := false
	p := tp.project("a")
	p.Served = func() bool { return open }
	s, home := multiEnv(t, p)
	putInbox(t, home, "a.json", inboxDraft("R-a-1", "s"))
	if _, err := s.Drafts().Inbox(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Tick(ctx); err != nil {
		t.Fatal(err)
	}
	if st, _ := stepRowOf(t, s, "R-a-1/S1"); st != "queued" || tp.code.starts != 0 {
		t.Fatalf("closed gate: step is %s with %d code sessions started, want queued and none", st, tp.code.starts)
	}
	open = true
	if _, err := s.Tick(ctx); err != nil {
		t.Fatal(err)
	}
	if st, _ := stepRowOf(t, s, "R-a-1/S1"); st != "running" || tp.code.starts != 1 {
		t.Fatalf("open gate: step is %s with %d code sessions started, want running and one", st, tp.code.starts)
	}
}
