package bpapply

import (
	"context"
	"errors"
	"slices"
	"testing"
)

type sweepCleaner struct {
	recCleaner
	broken string
}

func (c *sweepCleaner) SweepRefs(ctx context.Context, reqID string, dropped bool, pr int) error {
	_ = c.recCleaner.SweepRefs(ctx, reqID, dropped, pr)
	if reqID == c.broken {
		return errors.New("locked")
	}
	return nil
}

// test:sweep-refs-finished-only (D-670): only finished requirements are swept
// (merged and done, or dropped with no open pull request, and no live Run), a
// few per pass, once each, and a failed one again on a later pass.
func TestSweepRefsFinishedOnly(t *testing.T) {
	e := newBPEnv(t)
	for _, id := range []string{"R-p-1", "R-p-2", "R-p-3", "R-p-4", "R-p-5", "R-p-6", "R-p-7"} {
		e.req(id, "")
	}
	merged := func(id string, n int) {
		e.exec(`UPDATE requirements SET bp = json_set(COALESCE(bp, '{}'), '$.state', 'done') WHERE id = ?`, id)
		e.exec(`INSERT INTO pull_requests (req_id, number, head_branch, state) VALUES (?, ?, 'b', 'merged')`, id, n)
	}
	merged("R-p-1", 1)
	e.exec(`INSERT INTO pull_requests (req_id, number, head_branch, state) VALUES ('R-p-2', 2, 'b', 'merged')`) // merged, not done yet
	merged("R-p-3", 3)
	e.exec(`INSERT INTO runs (id, req_id, role, status, spec_version, dir, config_rev, started_at)
		VALUES ('u3', 'R-p-3', 'coder', 'pending', 1, '/r/u3', 1, 't')`)
	e.exec(`UPDATE requirements SET dropped_reason = 'cancelled' WHERE id IN ('R-p-4', 'R-p-5')`)
	e.exec(`INSERT INTO pull_requests (req_id, number, head_branch, state) VALUES ('R-p-5', 5, 'b', 'open')`) // CleanDropped closes it first
	merged("R-p-6", 6)
	merged("R-p-7", 7)
	c := &sweepCleaner{broken: "R-p-1"}
	tries := map[string]int{}
	pass := func() []string {
		c.calls = nil
		SweepRefs(context.Background(), e.stores.Work, func(string) Cleaner { return c }, t.Logf, tries, 2)
		return c.calls
	}
	for i, want := range [][]string{
		{"sweep:R-p-1 dropped=false pr=1", "sweep:R-p-4 dropped=true pr=0"},
		{"sweep:R-p-6 dropped=false pr=6", "sweep:R-p-7 dropped=false pr=7"},
		{"sweep:R-p-1 dropped=false pr=1"}, // the failed one, after the others
	} {
		if got := pass(); !slices.Equal(got, want) {
			t.Fatalf("pass %d: %v, want %v", i+1, got, want)
		}
	}
	c.broken = ""
	pass()
	if got := pass(); len(got) != 0 {
		t.Errorf("done requirements swept again: %v", got)
	}
}
