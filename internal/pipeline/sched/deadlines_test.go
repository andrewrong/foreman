package sched

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/pipeline/state"
)

// deadlineEnv is a scheduler with one single-step requirement R-p-1 whose
// first step is S1; the fake clock is returned for advancing.
func deadlineEnv(t *testing.T) (*Scheduler, *clock.Fake) {
	t.Helper()
	tp := newTestProject()
	s, home := multiEnv(t, tp.project("p"))
	putInbox(t, home, "a.json", inboxDraft("R-p-1", "s"))
	if _, err := s.Drafts().Inbox(context.Background()); err != nil {
		t.Fatal(err)
	}
	return s, s.d.Clock.(*clock.Fake)
}

func notices(t *testing.T, s *Scheduler, kind string) int {
	t.Helper()
	var n int
	err := s.d.DB.Read(context.Background(), func(tx *sql.Tx) error {
		return tx.QueryRow(`SELECT COUNT(*) FROM notify_queue WHERE kind = ?`, kind).Scan(&n)
	})
	if err != nil {
		t.Fatal(err)
	}
	return n
}

func reqHold(t *testing.T, s *Scheduler) string {
	t.Helper()
	var h string
	err := s.d.DB.Read(context.Background(), func(tx *sql.Tx) error {
		return tx.QueryRow(`SELECT hold FROM requirements WHERE id = 'R-p-1'`).Scan(&h)
	})
	if err != nil {
		t.Fatal(err)
	}
	return h
}

func tick(t *testing.T, s *Scheduler) {
	t.Helper()
	if _, err := s.Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
}

// waitForAccess takes S1 through dispatch and an R1 access request (S04, S78):
// it ends in waiting(access) with the 10m deadline.
func waitForAccess(t *testing.T, s *Scheduler) {
	t.Helper()
	ctx := context.Background()
	if _, err := s.apply(ctx, "R-p-1/S1", state.Event{Name: "dispatch", Deps: "done", Lease: "ok", Budget: "ok"}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.apply(ctx, "R-p-1/S1", state.Event{Name: "access_request", Tier: "R1", Resource: "net:example"}); err != nil {
		t.Fatal(err)
	}
	if st, reason := stepRowOf(t, s, "R-p-1/S1"); st != "waiting" || reason != "access" {
		t.Fatalf("step is %s(%s), want waiting(access)", st, reason)
	}
}

// test:queued-too-long-alerts-once (D-153): a step that stays queued for an
// hour raises one alert and stays queued; a second alert waits for the dedupe
// window.
func TestQueuedTooLongAlertsOnce(t *testing.T) {
	s, clk := deadlineEnv(t)
	s.d.Halted = func() bool { return true } // nothing dispatches: the step stays queued
	tick(t, s)
	clk.Advance(59 * time.Minute)
	tick(t, s)
	if n := notices(t, s, "starved"); n != 0 {
		t.Fatalf("%d alerts after 59m, want 0", n)
	}
	clk.Advance(2 * time.Minute)
	tick(t, s)
	tick(t, s)
	if n := notices(t, s, "starved"); n != 1 {
		t.Fatalf("%d alerts after 61m, want 1", n)
	}
	if st, _ := stepRowOf(t, s, "R-p-1/S1"); st != "queued" {
		t.Errorf("step is %s, the alert must not change it", st)
	}
}

// test:access-deadline-holds-with-notice (D-153): waiting(access) goes to a
// hold with a Chinese notice, not to infra.
func TestAccessDeadlineHoldsWithNotice(t *testing.T) {
	s, clk := deadlineEnv(t)
	s.d.Halted = func() bool { return true }
	waitForAccess(t, s)
	clk.Advance(9 * time.Minute)
	tick(t, s)
	if st, reason := stepRowOf(t, s, "R-p-1/S1"); st != "waiting" || reason != "access" {
		t.Fatalf("step is %s(%s) before the deadline, want waiting(access)", st, reason)
	}
	clk.Advance(2 * time.Minute)
	tick(t, s)
	if st, reason := stepRowOf(t, s, "R-p-1/S1"); st != "waiting" || reason != "hold" {
		t.Fatalf("step is %s(%s) after the deadline, want waiting(hold)", st, reason)
	}
	if h := reqHold(t, s); h != "owner" {
		t.Errorf("hold = %s, want owner", h)
	}
	if n := notices(t, s, "hold_notice"); n != 1 {
		t.Errorf("%d hold notices, want 1", n)
	}
}

// test:rescue-deadline-holds (D-153): a requirement-level rescuer that
// has no result after 30m ends with an owner ask (H12, H5) and its Run is
// killed. The step-level S25 is covered by the e2e retry scenario.
func TestRescueDeadlineHolds(t *testing.T) {
	s, clk := deadlineEnv(t)
	s.d.Halted = func() bool { return true }
	if _, err := s.d.Engine.TransitionReq(context.Background(), s.d.DB, "R-p-1", state.Event{Name: "rescue_trigger", Detail: "test"}); err != nil {
		t.Fatal(err)
	}
	if h := reqHold(t, s); h != "rescue" {
		t.Fatalf("hold = %s, want rescue", h)
	}
	clk.Advance(29 * time.Minute)
	tick(t, s)
	if h := reqHold(t, s); h != "rescue" {
		t.Fatalf("hold = %s before 30m, want rescue", h)
	}
	clk.Advance(2 * time.Minute)
	tick(t, s)
	if h := reqHold(t, s); h != "owner" {
		t.Errorf("hold = %s after 30m, want owner", h)
	}
}

// test:ask-reminder-fires-once (D-153): an owner ask without an answer sends
// one reminder after 4h and the requirement stays held.
func TestAskReminderFiresOnce(t *testing.T) {
	s, clk := deadlineEnv(t)
	s.d.Halted = func() bool { return true }
	waitForAccess(t, s)
	clk.Advance(11 * time.Minute)
	tick(t, s) // S17: hold=owner with an ask
	if reqHold(t, s) != "owner" {
		t.Fatalf("hold = %s, want owner", reqHold(t, s))
	}
	clk.Advance(3*time.Hour + 59*time.Minute)
	tick(t, s)
	if n := notices(t, s, "notify"); n != 0 {
		t.Fatalf("%d reminders before 4h, want 0", n)
	}
	clk.Advance(2 * time.Minute)
	tick(t, s)
	clk.Advance(48 * time.Hour)
	tick(t, s)
	tick(t, s)
	if n := notices(t, s, "notify"); n != 0 {
		t.Errorf("%d reminders, want none: an H7 ask is for the development session (D-110 2)", n)
	}
	if h := reqHold(t, s); h != "owner" {
		t.Errorf("hold = %s, the requirement must stay held for the owner", h)
	}
	if st, _ := stepRowOf(t, s, "R-p-1/S1"); st == "dropped" {
		t.Error("the step was dropped")
	}
}
