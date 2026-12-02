package sched

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/spec/model"
)

// recStage is a code stage that logs the step of every session it starts.
type recStage struct {
	countingStage
	log *[]string
}

func (r *recStage) Start(ctx context.Context, job SessionJob, lock func() error) (Proc, error) {
	*r.log = append(*r.log, job.StepID)
	return r.countingStage.Start(ctx, job, lock)
}

// shareEnv serves projects a and b on one session worker, with the given
// shares, drafts in the inbox and priorities set afterwards.
func shareEnv(t *testing.T, share map[string]int, ids []string, prio map[string]string) (*Scheduler, *[]string) {
	t.Helper()
	var log []string
	mk := func(name string) Project {
		p := newTestProject().project(name)
		p.Code = &recStage{log: &log}
		p.Share = share[name]
		return p
	}
	s, home := multiEnv(t, mk("a"), mk("b"))
	for _, id := range ids {
		putInbox(t, home, id+".json", inboxDraft(id, "s"))
	}
	if handled, err := s.Drafts().Inbox(context.Background()); err != nil || !handled {
		t.Fatalf("inbox = %v, %v", handled, err)
	}
	for id, p := range prio {
		sqlExec(t, s, `UPDATE requirements SET priority = ? WHERE id = ?`, p, id)
	}
	return s, &log
}

func sqlExec(t *testing.T, s *Scheduler, q string, args ...any) {
	t.Helper()
	err := s.d.DB.Write(context.Background(), func(tx *sql.Tx) error {
		_, err := tx.Exec(q, args...)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
}

// freeSlot ends every running step the way a finished session does for the
// Gate (lease back, step dropped) so the next Tick has one free worker.
func freeSlot(t *testing.T, s *Scheduler) {
	t.Helper()
	var ids []string
	err := s.d.DB.Read(context.Background(), func(tx *sql.Tx) error {
		return each(tx, `SELECT id FROM steps WHERE state = 'running'`, func(r *sql.Rows) error {
			var id string
			if err := r.Scan(&id); err != nil {
				return err
			}
			ids = append(ids, id)
			return nil
		})
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range ids {
		s.release(s.peekLease(id))
		s.mu.Lock()
		delete(s.leases, id)
		s.mu.Unlock()
		sqlExec(t, s, `UPDATE steps SET state = 'dropped', reason = 'test' WHERE id = ?`, id)
	}
}

// ticks runs n Ticks, freeing the worker after each, and returns the projects
// of all sessions started so far, in order, like "abab".
func ticks(t *testing.T, s *Scheduler, log *[]string, n int) string {
	t.Helper()
	for i := 0; i < n; i++ {
		s.d.Clock.(interface{ Advance(time.Duration) }).Advance(time.Second)
		if _, err := s.Tick(context.Background()); err != nil {
			t.Fatal(err)
		}
		freeSlot(t, s)
	}
	var b strings.Builder
	for _, id := range *log {
		b.WriteString(model.ProjectOf(id))
	}
	return b.String()
}

func reqs(project string, from, n int) []string {
	var out []string
	for i := 0; i < n; i++ {
		out = append(out, fmt.Sprintf("R-%s-%d", project, from+i))
	}
	return out
}

// test:projects-share-the-session-slots (D-211): project a has the lower
// requirement numbers, so by D-189 alone it would take every slot before b gets
// one. With equal shares the two alternate; with shares 1 and 3 b gets three
// sessions for every one of a.
func TestProjectsShareTheSessionSlots(t *testing.T) {
	ids := append(reqs("a", 1, 4), reqs("b", 10, 4)...)
	s, log := shareEnv(t, map[string]int{"a": 1, "b": 1}, ids, nil)
	if got := ticks(t, s, log, 6); got != "ababab" {
		t.Errorf("equal shares: sessions went to %q, want ababab", got)
	}
	s, log = shareEnv(t, map[string]int{"a": 1, "b": 3}, ids, nil)
	if got := ticks(t, s, log, 4); strings.Count(got, "b") != 3 || strings.Count(got, "a") != 1 {
		t.Errorf("shares 1:3: sessions went to %q, want three b and one a", got)
	}
	s, log = shareEnv(t, nil, ids, nil) // no share set: equal
	if got := ticks(t, s, log, 4); got != "abab" {
		t.Errorf("default shares: sessions went to %q, want abab", got)
	}
}

// test:p0-preempts-project-share (D-211): a P0 requirement of any project goes
// before the share order, even when its project is far ahead of the other one.
func TestP0PreemptsProjectShare(t *testing.T) {
	ids := append(reqs("a", 1, 3), reqs("b", 10, 3)...)
	s, log := shareEnv(t, nil, ids, map[string]string{"R-b-12": "P0"})
	s.mu.Lock()
	s.pass = map[string]int64{"a": 0, "b": 50 * strideUnit} // b is far ahead
	s.vtime = 50 * strideUnit
	s.mu.Unlock()
	if got := ticks(t, s, log, 1); got != "b" || (*log)[0] != "R-b-12/S1" {
		t.Fatalf("first session %v, want the P0 step R-b-12/S1 although b is ahead", *log)
	}
	if got := ticks(t, s, log, 1); got != "ba" {
		t.Errorf("after the P0, sessions went %q, want a next (b is ahead)", got)
	}
}

// test:quota-scarce-lets-only-p0-p1-start (D-210): while the quota is scarce a
// P2 step stays queued and only a P1 step starts; afterwards the P2 steps start.
func TestQuotaScarceLetsOnlyP0P1Start(t *testing.T) {
	ids := []string{"R-a-1", "R-a-2", "R-b-10"}
	s, log := shareEnv(t, nil, ids, map[string]string{"R-a-2": "P1"})
	scarce := true
	s.d.Scarce = func() bool { return scarce }
	if got := ticks(t, s, log, 3); got != "a" || (*log)[0] != "R-a-2/S1" {
		t.Fatalf("while scarce sessions started for %v, want only the P1 step R-a-2/S1", *log)
	}
	if st, _ := stepRowOf(t, s, "R-a-1/S1"); st != "queued" {
		t.Errorf("the P2 step is %s while scarce, want queued", st)
	}
	scarce = false
	if got := ticks(t, s, log, 2); got != "aab" && got != "aba" {
		t.Errorf("after the scarce window sessions went %q, want the P2 steps of both projects", got)
	}
}
