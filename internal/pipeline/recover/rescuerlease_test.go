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

// D-270: no role is special-cased by name any more. A leftover Run of a
// blueprint requirement without a step id (whatever its role column says) is
// leased under the requirement's pseudo step, like every other blueprint Run.
func TestStartupLeaseKeyIgnoresRetiredRescuerRole(t *testing.T) {
	ctx := context.Background()
	clk := clock.NewFake(time.Unix(1_800_000_000, 0))
	stores, err := sqlite.Open(ctx, t.TempDir(), clk)
	if err != nil {
		t.Fatal(err)
	}
	defer stores.Close()
	spec := model.Spec{Title: "t", Goal: "g", Change: []string{"c"}, Outcome: []model.Acceptance{{ID: "A1", EARS: "e", Verify: model.VerifyTest, VerifyDetail: "d", SandboxOK: true}}}
	req := model.Requirement{ID: "R-x-1", Kind: model.KindFeature, Source: model.SourceOwner, Priority: model.P2, SpecVersion: 1, Spec: spec,
		Branch: "foreman/R-x-1", Flow: model.FlowBlueprint, Hold: model.HoldNone, Status: model.StatusSubmitted, Size: model.SizeM}
	if err := state.InsertRequirement(ctx, stores.Work, req); err != nil {
		t.Fatal(err)
	}
	err = stores.Work.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO runs (id, req_id, role, status, model, spec_version, snapshot_id, harness, dir, config_rev, scope, reserved, started_at, pid, pid_start)
			VALUES ('r1', ?, 'rescuer', 'running', 'opus', 1, 'snap', 'claude', 'runs/r1', 1, 'requirement', '[{"resource":"local/slots/session","amount":1}]', 'x', 4242, 'x')`, req.ID)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	led := ledger.New()
	g := gate.New(gate.Options{Clock: clk, Config: meter.DefaultConfig(), Meters: meter.NewStore(), Ledger: led})
	rep, err := Startup(ctx, Deps{Stores: stores, Gate: g, Ledger: led, Project: "p", Home: shortHome(t)})
	if err != nil {
		t.Fatal(err)
	}
	if rep.Leases["R-x-1/S1"] == nil || len(rep.Leases) != 1 {
		t.Errorf("leases by key: %v, want one under R-x-1/S1", rep.Leases)
	}
}
