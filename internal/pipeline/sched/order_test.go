package sched

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/pipeline/lifecycle"
	"github.com/andrewrong/foreman/internal/spec/model"
)

// test:dispatch-order-is-priority-class-wait-number (D-189): the one order of
// everything that wants a slot: effective priority, then nearer to done, then
// longer wait, then the requirement number as a number, then seq.
func TestDispatchOrderIsPriorityClassWaitNumber(t *testing.T) {
	t0 := time.Unix(1_800_000_000, 0)
	c := func(level, class int, since time.Time, req string, seq int) cand {
		return cand{level: level, class: class, since: since, reqID: req, num: reqNum(req), seq: seq}
	}
	order := []cand{
		c(0, classNew, t0, "R-x-90", 1),               // P0 beats everything below it
		c(1, classMerge, t0, "R-x-90", 1),             // then the closest to done
		c(1, classFinish, t0, "R-x-90", 1),            // review, check, fix, rescue
		c(1, classStartedCode, t0, "R-x-90", 1),       // code already begun
		c(1, classNew, t0, "R-x-90", 1),               // new code or planning
		c(1, classNew, t0.Add(time.Hour), "R-x-2", 1), // a shorter wait comes later
		c(1, classNew, time.Time{}, "R-x-1", 1),       // an unknown wait is the shortest
		c(2, classMerge, t0, "R-x-44", 1),             // equal waits: R-x-44 ...
		c(2, classMerge, t0, "R-x-100", 1),            // ... before R-x-100 (a number, not a string)
		c(2, classMerge, t0, "R-y-100", 1),            // then the id
		c(2, classMerge, t0, "R-y-100", 2),            // then seq
		c(3, classMerge, t0, "R-x-1", 1),              // P3 last however near to done
	}
	for i := range order {
		for j := range order {
			if got, want := order[i].before(order[j]), i < j; got != want {
				t.Errorf("before(#%d, #%d) = %v, want %v", i, j, got, want)
			}
		}
	}
}

// test:priority-aging-raises-p2-p3-up-to-p1 (D-187): each 12 hours of queue wait
// raises a P2 or P3 step one level, never above P1; P0 and P1 stay as they are;
// a step that does not wait (zero since) does not age. Only the injected clock
// counts.
func TestPriorityAgingRaisesP2P3UpToP1(t *testing.T) {
	w := newTestWorld(t)
	start := w.clk.Now()
	for _, tc := range []struct {
		base  string
		wait  time.Duration
		level int
	}{
		{"P2", 11 * time.Hour, 2}, {"P2", 12 * time.Hour, 1}, {"P2", 100 * time.Hour, 1},
		{"P3", 12 * time.Hour, 2}, {"P3", 24 * time.Hour, 1}, {"P3", 72 * time.Hour, 1},
		{"P1", 100 * time.Hour, 1}, {"P0", 100 * time.Hour, 0},
	} {
		if got := w.s.effLevel("R-a-1", tc.base, start.Add(-tc.wait)); got != tc.level {
			t.Errorf("%s waited %v: level %d, want %d", tc.base, tc.wait, got, tc.level)
		}
	}
	if got := w.s.effLevel("R-a-1", "P3", time.Time{}); got != 3 {
		t.Errorf("a step that does not wait must not age: level %d", got)
	}
}

func (w *smWorld) submitPrio(t *testing.T, prio string, after ...string) string {
	t.Helper()
	w.nextReq++
	id := fmt.Sprintf("R-a-%d", w.nextReq)
	d := inboxDraft(id, "s")
	if prio != "" {
		d["priority"] = prio
	}
	if len(after) > 0 {
		d["after"] = model.AfterOf(after)
	}
	raw, err := json.Marshal(d)
	if err != nil {
		t.Fatal(err)
	}
	dir := lifecycle.InboxDir(w.home)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, id+".json"), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	return id
}

// jump moves the requirement counter so that the next submitted id is R-a-n.
func (w *smWorld) jump(n int) { w.nextReq = n - 1 }

// firstRuns lists the requirements in the order their first Run began.
func (w *smWorld) firstRuns(t *testing.T) []string {
	t.Helper()
	var out []string
	seen := map[string]bool{}
	err := w.stores.Work.Read(context.Background(), func(tx *sql.Tx) error {
		return each(tx, `SELECT req_id FROM runs ORDER BY started_at, id`, func(sc *sql.Rows) error {
			var id string
			if err := sc.Scan(&id); err != nil {
				return err
			}
			if !seen[id] {
				seen[id] = true
				out = append(out, id)
			}
			return nil
		})
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// test:free-slot-goes-to-first-in-order (D-189): one session slot; the slot goes
// by the one order, not by requirement id and not by priority alone. R-a-200 is
// P3 but a P0 requirement waits for it (inherited priority), R-a-44 and R-a-100
// are P2 and wait equally (44 first: a number, not a string), R-a-7 is P2 too
// but queued later (a shorter wait goes after a longer one whatever its number).
func TestFreeSlotGoesToFirstInOrder(t *testing.T) {
	w := newTestWorld(t)
	w.slots = 1
	if err := w.restart(); err != nil {
		t.Fatal(err)
	}
	w.jump(100)
	r100 := w.submitPrio(t, "P2")
	w.jump(44)
	r44 := w.submitPrio(t, "P2")
	w.jump(200)
	r200 := w.submitPrio(t, "P3")
	w.jump(300)
	r300 := w.submitPrio(t, "P0", r200)
	w.step(t)
	w.jump(7)
	r7 := w.submitPrio(t, "P2")
	w.until(t, "everything is merged", func(smSnap) bool {
		return w.merged(t, r100) && w.merged(t, r44) && w.merged(t, r200) && w.merged(t, r300) && w.merged(t, r7)
	})
	var got []string
	for _, id := range w.firstRuns(t) {
		if id != r300 { // it can only start after R-a-200 merged: no order to read from it
			got = append(got, id)
		}
	}
	if want := fmt.Sprint([]string{r200, r44, r100, r7}); fmt.Sprint(got) != want {
		t.Fatalf("slot order %v, want %s", got, want)
	}
}

// test:wake-follows-dispatch-order (D-189): waiting steps whose prerequisite
// merged wake in the dispatch order (priority, then requirement number as a
// number), not in the string order of their ids.
func TestWakeFollowsDispatchOrder(t *testing.T) {
	w := newTestWorld(t)
	first := w.submitPrio(t, "")
	w.jump(9)
	a := w.submitPrio(t, "", first)
	b := w.submitPrio(t, "", first)   // R-a-10
	c := w.submitPrio(t, "P0", first) // R-a-11
	w.until(t, "the prerequisite is merged", func(smSnap) bool { return w.merged(t, first) })
	var woken []string
	for i := 0; i < 10 && len(woken) < 3; i++ {
		w.step(t)
		woken = woken[:0]
		for _, ap := range w.applied {
			if ap.ev.Name == "deps_done" {
				woken = append(woken, ap.step)
			}
		}
	}
	want := []string{c + "/S1", a + "/S1", b + "/S1"}
	if fmt.Sprint(woken) != fmt.Sprint(want) {
		t.Fatalf("deps_done order %v, want %v", woken, want)
	}
}

// test:dispatch-failure-does-not-stop-later-candidates (D-189): one candidate
// that cannot be dispatched (its prerequisite list is unreadable) is reported in
// the Tick's error, and the candidates after it in the order are still
// dispatched in the same Tick.
func TestDispatchFailureDoesNotStopLaterCandidates(t *testing.T) {
	w := newTestWorld(t)
	ctx := context.Background()
	w.s.d.Halted = func() bool { return true } // the drafts are taken in, nothing starts
	bad := w.submitPrio(t, "")
	good := w.submitPrio(t, "")
	if _, err := w.s.Tick(ctx); err != nil {
		t.Fatal(err)
	}
	err := w.stores.Work.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `UPDATE requirements SET after = '{}' WHERE id = ?`, bad)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	w.s.d.Halted = nil
	_, err = w.s.Tick(ctx)
	if err == nil || !strings.Contains(err.Error(), bad) {
		t.Fatalf("Tick error %v, want it to name %s", err, bad)
	}
	if n := w.count(t, `SELECT COUNT(*) FROM runs WHERE req_id = ?`, good); n != 1 {
		t.Fatalf("%s started %d Runs in the Tick where %s failed, want 1", good, n, bad)
	}
}

// test:wake-failure-does-not-stop-other-steps (D-189): a waiting step whose
// requirement cannot be read is reported with its step id, and the other
// waiting steps still wake and run to merge.
func TestWakeFailureDoesNotStopOtherSteps(t *testing.T) {
	w := newTestWorld(t)
	ctx := context.Background()
	first := w.submitPrio(t, "")
	bad := w.submitPrio(t, "", first)
	good := w.submitPrio(t, "", first)
	w.until(t, "both dependants wait for the prerequisite", func(smSnap) bool {
		return w.count(t, `SELECT COUNT(*) FROM steps WHERE state = 'waiting' AND req_id IN (?, ?)`, bad, good) == 2
	})
	err := w.stores.Work.Write(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `INSERT INTO pull_requests (req_id, number, head_branch, head_sha, state) VALUES (?, 1, 'b', 'h', 'merged')`, first); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `UPDATE requirements SET spec = '[]' WHERE id = ?`, bad)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	_, err = w.s.wake(ctx)
	if err == nil || !strings.Contains(err.Error(), bad+"/S1") {
		t.Fatalf("wake error %v, want it to name %s/S1", err, bad)
	}
	for _, ap := range w.applied {
		if ap.ev.Name == "deps_done" && ap.step == good+"/S1" {
			return
		}
	}
	t.Fatalf("%s/S1 was not woken although only %s could not be read: %v", good, bad, w.applied)
}
