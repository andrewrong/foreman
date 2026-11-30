package recover

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/pipeline/state"
	"github.com/andrewrong/foreman/internal/resource/gate"
	"github.com/andrewrong/foreman/internal/resource/ledger"
	"github.com/andrewrong/foreman/internal/resource/meter"
	"github.com/andrewrong/foreman/internal/spec/model"
	"github.com/andrewrong/foreman/internal/store/sqlite"
)

// A planner Run belongs to a requirement, not to a step: after a restart its
// lease is handed back under the run id, so two planners of different
// requirements do not collide on an empty step id.
func TestStartupAdoptsPlannerLeasesByRunID(t *testing.T) {
	ctx := context.Background()
	clk := clock.NewFake(time.Unix(1_800_000_000, 0))
	stores, err := sqlite.Open(ctx, t.TempDir(), clk)
	if err != nil {
		t.Fatal(err)
	}
	defer stores.Close()
	spec := model.Spec{Title: "t", Goal: "g", Change: []string{"c"}, Outcome: []model.Acceptance{{ID: "A1", EARS: "e", Verify: model.VerifyTest, VerifyDetail: "d", SandboxOK: true}}}
	for _, id := range []string{"R-p-1", "R-p-2"} {
		req := model.Requirement{ID: id, Kind: model.KindFeature, Source: model.SourceOwner, Priority: model.P2, SpecVersion: 1, Spec: spec,
			Branch: "foreman/" + id, Hold: model.HoldNone, Status: model.StatusSubmitted, Size: model.SizeM}
		if err := state.InsertRequirement(ctx, stores.Work, req); err != nil {
			t.Fatal(err)
		}
		run := "r" + id[len(id)-1:]
		err := stores.Work.Write(ctx, func(tx *sql.Tx) error {
			_, err := tx.ExecContext(ctx, `INSERT INTO runs (id, req_id, role, status, model, spec_version, snapshot_id, harness, dir, config_rev, reserved, started_at, pid, pid_start)
				VALUES (?, ?, 'planner', 'running', 'opus', 1, 'snap', 'claude', ?, 1, '[{"resource":"local/slots/session","amount":1}]', 'x', 4242, 'x')`,
				run, id, "runs/"+run)
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	led := ledger.New()
	g := gate.New(gate.Options{Clock: clk, Config: meter.DefaultConfig(), Meters: meter.NewStore(), Ledger: led})
	rep, err := Startup(ctx, Deps{Stores: stores, Gate: g, Ledger: led, Project: "p", Home: shortHome(t)})
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Leases) != 2 || rep.Leases["r1"] == nil || rep.Leases["r2"] == nil {
		t.Errorf("leases by key: %v, want one each for r1 and r2", rep.Leases)
	}
}
