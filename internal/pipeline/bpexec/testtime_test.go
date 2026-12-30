package bpexec

import (
	"context"
	"database/sql"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/pipeline/bpapply"
	"github.com/andrewrong/foreman/internal/pipeline/state"
	"github.com/andrewrong/foreman/internal/pipeline/state/blueprint"
	"github.com/andrewrong/foreman/internal/pipeline/state/blueprint/fx"
	"github.com/andrewrong/foreman/internal/spec/model"
	"github.com/andrewrong/foreman/internal/store/sqlite"
)

const slowReq = "R-p-1"

func (r *checkRig) state() (m blueprint.Machine) {
	r.t.Helper()
	if err := r.st.Work.Read(r.ctx, func(tx *sql.Tx) (err error) {
		m, err = fx.Load(r.ctx, tx, slowReq)
		return err
	}); err != nil {
		r.t.Fatal(err)
	}
	return m
}

func newCheckRig(t *testing.T, live []int) *checkRig {
	t.Helper()
	base := &tierRig{t: t, ctx: context.Background(), dir: t.TempDir(), slot: true, coder: "sonnet"}
	clk := clock.NewFake(time.Unix(1_800_000_000, 0))
	st, err := sqlite.Open(base.ctx, filepath.Join(base.dir, "db"), clk)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	base.st = st
	insertReq(t, base, slowReq, model.FlowBlueprint)
	base.sql(`UPDATE requirements SET spec = json_set(spec, '$.sizing', json('{"est_lines": 500}')) WHERE id = 'R-p-1'`)
	r := &checkRig{tierRig: base, durSec: live}
	base.e = &Exec{DB: st.Work, Clock: clk, Host: r, Life: &bpapply.Blueprint{DB: st.Work, Clock: clk}}
	return r
}

func insertReq(t *testing.T, r *tierRig, id string, flow model.Flow) {
	t.Helper()
	if err := state.InsertRequirement(r.ctx, r.st.Work, model.Requirement{ID: id, Kind: model.KindFeature, Source: model.SourceOwner, Priority: model.P2,
		SpecVersion: 1, Branch: "b-" + id, Size: model.SizeS, Status: model.StatusSubmitted, Hold: model.HoldNone, Flow: flow,
		Spec: model.Spec{Title: "t", Goal: "g", Change: []string{"c"},
			Outcome: []model.Acceptance{{ID: "A1", EARS: "e", Verify: model.VerifyTest, VerifyDetail: "d", SandboxOK: true}}}}); err != nil {
		t.Fatal(err)
	}
}

// checkRig is tierRig with a check stage: each check Run leaves the command
// times of one `go test` with the given duration and limit, then fails, so the
// requirement goes back to coding and is checked again.
type checkRig struct {
	*tierRig
	durSec []int
	checks int
}

func (r *checkRig) Exec(_ context.Context, _, run, _ string) (*model.Event, error) {
	switch r.state().State {
	case blueprint.Checking:
		sec := r.durSec[min(r.checks, len(r.durSec)-1)]
		r.checks++
		writeFile(r.t, filepath.Join(r.Dir(run), model.CmdTimesFile),
			fmt.Sprintf(`{"p":"l0","k":"test","l":"go test ./x/...","s":1,"d":%d,"t":120000,"x":0}`+"\n"+
				`{"p":"l0","k":"lint","l":"golangci-lint run","s":2,"d":100000,"t":120000,"x":0}`+"\n", sec*1000))
		return &model.Event{Name: model.EventCheckFail, FailingTests: []string{fmt.Sprintf("T%d", r.checks)}, LogTail: fmt.Sprintf("boom %d", r.checks)}, nil
	}
	r.sql(`UPDATE runs SET status = 'running', pid = 1, pid_start = '1' WHERE id = '` + run + `'`)
	return &model.Event{Name: model.EventRunOK}, nil
}

func (r *checkRig) notes() (out []string) {
	r.t.Helper()
	if err := r.st.Work.Read(r.ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(r.ctx, `SELECT from_window || ': ' || text FROM main_notes WHERE from_window LIKE 'test-time:%' ORDER BY id`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var s string
			if err := rows.Scan(&s); err != nil {
				return err
			}
			out = append(out, s)
		}
		return rows.Err()
	}); err != nil {
		r.t.Fatal(err)
	}
	return out
}

// test:slow-test-command-noted-once (D-695): a test command over half its
// l0_budget.timeout in three consecutive checks of a project leaves one
// main-window note for the project, not one per check; two, or a fast run in
// between, leave none. A slow lint command is not a test command.
func TestSlowTestCommandNotedOnce(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		other       string // the requirement whose earlier checks are seeded
		prior, live []int  // test durations in seconds, oldest first
		notes       int
	}{
		"two in a row":       {"R-p-2", nil, []int{70, 70}, 0},
		"a fast run between": {"R-p-2", []int{70, 10}, []int{70, 70}, 0},
		"third in a row":     {"R-p-2", []int{70, 70}, []int{70}, 1},
		"then more":          {"R-p-2", []int{70, 70}, []int{70, 70, 70}, 1},
		"under half":         {"R-p-2", []int{60, 60}, []int{60}, 0},
		"another project":    {"R-q-1", []int{70, 70}, []int{70}, 0},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := newCheckRig(t, tc.live)
			insertReq(t, r.tierRig, tc.other, "")
			for i, sec := range tc.prior {
				r.sql(fmt.Sprintf(`INSERT INTO runs(id, req_id, role, status, outcome, spec_version, dir, config_rev, started_at, cmd_times)
					VALUES ('p%d', '%s', 'check', 'ended', 'ok', 1, 'd', 1, '2026-12-01T00:00:00Z',
					'{"cmds":[{"p":"l0","k":"test","l":"go test ./x/...","d":%d,"t":120000}]}')`, i, tc.other, sec*1000))
			}
			for i := 0; i < 60 && r.checks < len(tc.live); i++ {
				r.tick()
			}
			if r.checks != len(tc.live) {
				t.Fatalf("ran %d checks, want %d (state %s)", r.checks, len(tc.live), r.state().State)
			}
			got := r.notes()
			if len(got) != tc.notes {
				t.Fatalf("notes %q, want %d", got, tc.notes)
			}
			if tc.notes == 1 {
				for _, w := range []string{"go test ./x/...", "70s", "120s"} {
					if !strings.Contains(got[0], w) {
						t.Errorf("note %q lacks %s", got[0], w)
					}
				}
			}
		})
	}
}
