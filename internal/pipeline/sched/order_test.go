package sched

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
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

// test:free-slot-goes-to-first-in-order (D-189): one session slot, three
// requirements taken in from the inbox in one batch; the slot goes to them in
// the order of priority, not of requirement number, and never to two at once.
func TestFreeSlotGoesToFirstInOrder(t *testing.T) {
	w := newTestWorld(t)
	w.slots = 1
	if err := w.restart(); err != nil {
		t.Fatal(err)
	}
	ids := map[string]string{w.submitPrio(t, "P3"): "R-a-1", w.submitPrio(t, "P1"): "R-a-2", w.submitPrio(t, "P0"): "R-a-3"}
	var started []string
	seen := map[string]bool{}
	for i := 0; i < 40 && len(started) < len(ids); i++ {
		sn := w.step(t)
		running := 0
		for id := range ids {
			st, ok := sn.steps[id+"/S1"]
			if ok && st.state == "running" {
				running++
				if !seen[id] {
					seen[id] = true
					started = append(started, id)
				}
			}
		}
		if running > 1 {
			t.Fatalf("one slot, %d steps running", running)
		}
	}
	if got, want := fmt.Sprint(started), "[R-a-3 R-a-2 R-a-1]"; got != want {
		t.Fatalf("slot order %s, want %s (P0, P1, P3)", got, want)
	}
}
