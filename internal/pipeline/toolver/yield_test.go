package toolver

import (
	"context"
	"database/sql"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/spec/model"
)

// test:toolver-priority-p3 (D-540): the requirement the planner files is stored
// with priority P3, so it never outranks an owner's business requirement.
func TestToolverPriorityP3(t *testing.T) {
	t.Parallel()
	e := newPlanEnv(t, "p")
	e.mise["p"] = miseWith(`go = "1.20"`)
	if err := e.run(); err != nil {
		t.Fatal(err)
	}
	ids := e.reqs("p")
	if len(ids) != 1 {
		t.Fatalf("requirements = %v, want one", ids)
	}
	var prio string
	if err := e.work.Read(context.Background(), func(tx *sql.Tx) error {
		return tx.QueryRow(`SELECT priority FROM requirements WHERE id = ?`, ids[0]).Scan(&prio)
	}); err != nil {
		t.Fatal(err)
	}
	if prio != "P3" {
		t.Fatalf("stored priority = %q, want P3", prio)
	}
}

// test:toolver-open-cap (D-540): across all projects at most MaxOpen unfinished
// version-table requirements; the rest are filed on later runs as those finish,
// and an open one counts until it ends.
func TestToolverOpenCap(t *testing.T) {
	t.Parallel()
	e := newPlanEnv(t, "a", "b", "c", "d")
	for _, p := range e.served {
		e.mise[p] = miseWith(`go = "1.20"`)
	}
	total := func() (n int, per map[string]int) {
		per = map[string]int{}
		for _, p := range e.served {
			per[p] = len(e.reqs(p))
			n += per[p]
		}
		return n, per
	}
	for i := 0; i < 3; i++ { // repeated runs add nothing beyond the cap
		if err := e.run(); err != nil {
			t.Fatal(err)
		}
		e.clk.Advance(time.Hour)
	}
	if n, per := total(); n != 2 || per["a"] != 1 || per["b"] != 1 {
		t.Fatalf("filed %d (%v), want one each for a and b only", n, per)
	}
	e.end(e.reqs("a")[0]) // a finishes; it still differs but waits out the 24 h refile gap
	if err := e.run(); err != nil {
		t.Fatal(err)
	}
	if n, per := total(); n != 3 || per["c"] != 1 || per["d"] != 0 {
		t.Fatalf("after one finished: filed %d (%v), want c filed and d still waiting", n, per)
	}
	if err := e.run(); err != nil {
		t.Fatal(err)
	}
	if n, _ := total(); n != 3 {
		t.Fatalf("filed %d, want still 3 with two open (b, c)", n)
	}
}

// test:toolver-rejected-retry-cap (D-540): a draft the inbox rejects is retried
// at most twice, at least 24 h apart, then one note carries the reason; it is
// not retried on every run.
func TestToolverRejectedRetryCap(t *testing.T) {
	t.Parallel()
	e := newPlanEnv(t, "p")
	e.mise["p"] = miseWith(`go = "1.20"`)
	calls := 0
	e.submit = func(string, model.Draft) (string, []string, error) {
		calls++
		return "", []string{"goal: contains a private path"}, nil
	}
	attempt := func(wantCalls int, advance time.Duration) {
		t.Helper()
		_ = e.run() // a rejection is reported as an error
		if calls != wantCalls {
			t.Fatalf("submit calls = %d, want %d", calls, wantCalls)
		}
		e.clk.Advance(advance)
	}
	attempt(1, time.Hour)
	attempt(1, 2*time.Hour) // inside 24 h: no retry
	attempt(1, 22*time.Hour)
	attempt(2, 24*time.Hour) // first retry
	attempt(3, 24*time.Hour) // second retry
	if len(e.notes) != 0 {
		t.Fatalf("note before the retries ran out: %v", e.notes)
	}
	for i := 0; i < 3; i++ {
		if err := e.run(); err != nil {
			t.Fatalf("run after the cap: %v", err)
		}
		e.clk.Advance(48 * time.Hour)
	}
	if calls != 3 {
		t.Fatalf("submit calls = %d after the cap, want 3", calls)
	}
	if len(e.notes) != 1 || !strings.Contains(e.notes[0], "contains a private path") || !strings.Contains(e.notes[0], "p") {
		t.Fatalf("notes = %q, want one note with the project and the rejection reason", e.notes)
	}
	if err := e.store.Set("go", "1.27.5"); err != nil { // target changes: tried again
		t.Fatal(err)
	}
	_ = e.run()
	if calls != 4 {
		t.Fatalf("submit calls = %d after the target changed, want 4", calls)
	}
}
