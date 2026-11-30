package sched

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
	rw "github.com/andrewrong/foreman/internal/pipeline/sched/rows"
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

func dbExec(t *testing.T, s *Scheduler, q string, args ...any) {
	t.Helper()
	err := s.d.DB.Write(context.Background(), func(tx *sql.Tx) error {
		_, err := tx.Exec(q, args...)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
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

// setWaiting puts S1 into waiting(reason) with a deadline d after now.
func setWaiting(t *testing.T, s *Scheduler, reason string, d time.Duration) {
	t.Helper()
	dbExec(t, s, `UPDATE steps SET state = 'waiting', reason = ?, deadline = ? WHERE id = 'R-p-1/S1'`,
		reason, s.d.Clock.Now().Add(d).UTC().Format(rw.TimeLayout))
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
	setWaiting(t, s, "access", 10*time.Minute)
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

// test:rescue-deadline-holds (D-153): a rescuer that is silent for 30m ends in
// hold H5.
func TestRescueDeadlineHolds(t *testing.T) {
	s, clk := deadlineEnv(t)
	s.d.Halted = func() bool { return true }
	setWaiting(t, s, "rescue", 30*time.Minute)
	clk.Advance(29 * time.Minute)
	tick(t, s)
	if _, reason := stepRowOf(t, s, "R-p-1/S1"); reason != "rescue" {
		t.Fatalf("reason %s before 30m, want rescue", reason)
	}
	clk.Advance(2 * time.Minute)
	tick(t, s)
	if st, reason := stepRowOf(t, s, "R-p-1/S1"); st != "waiting" || reason != "hold" || reqHold(t, s) != "owner" {
		t.Errorf("step %s(%s) hold %s, want waiting(hold) and hold=owner", st, reason, reqHold(t, s))
	}
}

// test:ask-reminder-fires-once (D-153): an owner ask without an answer sends
// one reminder after 4h and the requirement stays held.
func TestAskReminderFiresOnce(t *testing.T) {
	s, clk := deadlineEnv(t)
	s.d.Halted = func() bool { return true }
	setWaiting(t, s, "access", -time.Minute)
	tick(t, s) // hold=owner with an ask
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
	if n := notices(t, s, "notify"); n != 1 {
		t.Errorf("%d reminders, want exactly 1", n)
	}
	if h := reqHold(t, s); h != "owner" {
		t.Errorf("hold = %s, the requirement must stay held for the owner", h)
	}
	if st, _ := stepRowOf(t, s, "R-p-1/S1"); st == "dropped" {
		t.Error("the step was dropped")
	}
}

// test:parked-reminder-repeats (D-153): a parked requirement is reminded
// every day and never dropped.
func TestParkedReminderRepeats(t *testing.T) {
	s, clk := deadlineEnv(t)
	s.d.Halted = func() bool { return true }
	dbExec(t, s, `UPDATE requirements SET hold = 'parked', parked = 1, hold_deadline = ? WHERE id = 'R-p-1'`,
		clk.Now().Add(24*time.Hour).UTC().Format(rw.TimeLayout))
	clk.Advance(23 * time.Hour)
	tick(t, s)
	if n := notices(t, s, "notify"); n != 0 {
		t.Fatalf("%d reminders before 1d, want 0", n)
	}
	for day := 1; day <= 3; day++ {
		clk.Advance(25 * time.Hour)
		tick(t, s)
		if n := notices(t, s, "notify"); n != day {
			t.Fatalf("%d reminders after %d days, want %d", n, day, day)
		}
	}
	if h := reqHold(t, s); h != "parked" {
		t.Errorf("hold = %s, want parked", h)
	}
}
