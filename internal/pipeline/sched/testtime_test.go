package sched

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/pipeline/state"
	"github.com/andrewrong/foreman/internal/spec/model"
)

// test:slow-test-run-is-told (D-695): when the L0 tests of a requirement's latest
// check were much slower than the project's recent passing checks, the coder's
// and the reviewer's brief both carry the two times; a run that is only a bit
// slower, slower by little, or judged against too little history says nothing.
func TestSlowTestRunIsTold(t *testing.T) {
	t.Parallel()
	type run struct {
		req, outcome string
		sec          int64
	}
	history := func(sec int64, n int) (out []run) {
		for i := range n {
			out = append(out, run{fmt.Sprintf("R-p-%d", i+2), "ok", sec})
		}
		return out
	}
	for _, tc := range []struct {
		name string
		runs []run
		want []string
	}{
		{"much slower", append(history(40, 5), run{"R-p-1", "ok", 100}), []string{"100s", "40s"}},
		{"under twice the median", append(history(40, 5), run{"R-p-1", "ok", 79}), nil},
		{"small in absolute terms", append(history(5, 5), run{"R-p-1", "ok", 30}), nil},
		{"too little history", append(history(40, 4), run{"R-p-1", "ok", 100}), nil},
		{"failed and other projects' runs are no history", append(history(40, 4),
			run{"R-p-9", "check_failed", 40}, run{"R-p-q-1", "ok", 40}, run{"R-p-1", "ok", 100}), nil},
		{"only the latest run counts", append(history(40, 5), run{"R-p-1", "check_failed", 100}, run{"R-p-1", "ok", 41}), nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var reqs, outcomes []string
			var secs []int64
			for _, r := range tc.runs {
				reqs, outcomes, secs = append(reqs, r.req), append(outcomes, r.outcome), append(secs, r.sec)
			}
			e, st, rq := checkedStep(t, reqs, outcomes, secs)
			ctx := context.Background()
			for _, role := range []string{RoleCoder, RoleReviewer} {
				b, err := e.s.contextInput(ctx, st, rq, role)
				if err != nil {
					t.Fatal(err)
				}
				if tc.want == nil && b.TestTime != "" {
					t.Errorf("%s: told %q, want nothing", role, b.TestTime)
				}
				for _, w := range tc.want {
					if !strings.Contains(b.TestTime, w) {
						t.Errorf("%s: brief says %q, want it to hold %s", role, b.TestTime, w)
					}
				}
			}
		})
	}
}

// checkedStep is step R-p-1/S1 of a project whose check Runs are given column
// by column, oldest first, each with its test time and a slow lint.
func checkedStep(t *testing.T, reqs, outcomes []string, secs []int64) (*inboxEnv, stepRow, reqRow) {
	t.Helper()
	e := newInboxEnv(t)
	e.s.d.Workspace = &packetWorkspace{}
	ctx := context.Background()
	seen := map[string]bool{}
	for _, id := range append([]string{"R-p-1"}, reqs...) {
		if seen[id] {
			continue
		}
		seen[id] = true
		if err := state.InsertRequirement(ctx, e.s.d.DB, model.Requirement{ID: id, Kind: "feature", Source: "owner", Priority: "P2",
			SpecVersion: 1, Branch: "b" + id, Size: "s", Status: "submitted"}); err != nil {
			t.Fatal(err)
		}
	}
	if err := state.InsertStep(ctx, e.s.d.DB, e.s.d.Clock, model.Step{ID: "R-p-1/S1", ReqID: "R-p-1", Type: "build", Goal: "g", State: "running", Stage: "code"}); err != nil {
		t.Fatal(err)
	}
	if err := e.s.d.DB.Write(ctx, func(tx *sql.Tx) error {
		for i, id := range reqs {
			ms := secs[i] * 1000
			rec := model.CmdRecord{Cmds: []model.CmdTime{{Phase: model.PhaseL0, Kind: model.KindTest, Label: "go test", DurMS: ms}},
				Totals: []model.CmdTotal{{Phase: model.PhaseL0, Kind: model.KindTest, Count: 1, WallMS: ms},
					{Phase: model.PhaseL0, Kind: model.KindLint, Count: 1, WallMS: 900_000}}}
			if _, err := tx.ExecContext(ctx, `INSERT INTO runs(id, req_id, role, status, outcome, spec_version, dir, config_rev, started_at, cmd_times)
				VALUES (?, ?, 'check', 'ended', ?, 1, 'd', 1, '2026-12-01T00:00:00Z', ?)`, fmt.Sprintf("r%02d", i), id, outcomes[i], rec.JSON()); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	st, err := e.s.loadStep(ctx, "R-p-1/S1")
	if err != nil {
		t.Fatal(err)
	}
	rq, err := e.s.loadReq(ctx, "R-p-1")
	if err != nil {
		t.Fatal(err)
	}
	return e, st, rq
}
