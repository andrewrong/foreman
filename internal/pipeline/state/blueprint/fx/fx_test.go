package fx_test

import (
	"context"
	"database/sql"
	"errors"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/pipeline/state"
	"github.com/andrewrong/foreman/internal/pipeline/state/blueprint"
	"github.com/andrewrong/foreman/internal/pipeline/state/blueprint/fx"
	"github.com/andrewrong/foreman/internal/spec/model"
	"github.com/andrewrong/foreman/internal/store/sqlite"
)

type env struct {
	t   *testing.T
	ctx context.Context
	db  *sqlite.DB
	clk *clock.Fake
}

func newEnv(t *testing.T) *env {
	t.Helper()
	clk := clock.NewFake(time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC))
	s, err := sqlite.Open(context.Background(), t.TempDir(), clk)
	if err != nil {
		t.Fatalf("open stores: %v", err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return &env{t: t, ctx: context.Background(), db: s.Work, clk: clk}
}

func (e *env) req(id string, flow model.Flow) {
	e.t.Helper()
	r := model.Requirement{ID: id, Kind: model.KindFeature, Source: model.SourceOwner, Priority: model.P2,
		SpecVersion: 1, Branch: "foreman/" + id, Hold: model.HoldNone, Status: model.StatusSubmitted,
		Size: model.SizeS, Flow: flow,
		Spec: model.Spec{Title: "t", Goal: "g", Change: []string{"c"},
			Outcome: []model.Acceptance{{ID: "A1", EARS: "e", Verify: model.VerifyTest, VerifyDetail: "d", SandboxOK: true}}}}
	if err := state.InsertRequirement(e.ctx, e.db, r); err != nil {
		e.t.Fatalf("insert requirement: %v", err)
	}
}

func (e *env) col(id, col string) string {
	e.t.Helper()
	var v string
	err := e.db.Read(e.ctx, func(tx *sql.Tx) error {
		return tx.QueryRow(`SELECT COALESCE(`+col+`, '') FROM requirements WHERE id = ?`, id).Scan(&v)
	})
	if err != nil {
		e.t.Fatal(err)
	}
	return v
}

// A blueprint requirement and a legacy one live side by side: each is moved by
// its own machine and refused by the other.
func TestBlueprintFlowRoutesLegacyAndNew(t *testing.T) {
	e := newEnv(t)
	e.req("R-t-1", model.FlowLegacy)
	e.req("R-t-2", model.FlowBlueprint)
	if e.col("R-t-1", "flow") != "legacy" || e.col("R-t-2", "flow") != "blueprint" {
		t.Fatalf("flows %q %q", e.col("R-t-1", "flow"), e.col("R-t-2", "flow"))
	}
	out, err := fx.Transition(e.ctx, e.db, "R-t-2", blueprint.Event{Name: "draft_valid", Branch: "foreman/R-t-2"})
	if err != nil || out.RowID != "B01" || out.To != blueprint.Queued {
		t.Fatalf("draft_valid: %v %+v", err, out)
	}
	if e.col("R-t-2", "bp") == "" {
		t.Fatal("the machine was not stored in requirements.bp")
	}
	// The legacy requirement is refused and nothing is written for it.
	_, err = fx.Transition(e.ctx, e.db, "R-t-1", blueprint.Event{Name: "draft_valid", Branch: "x"})
	if !errors.Is(err, fx.ErrWrongFlow) || e.col("R-t-1", "bp") != "" {
		t.Fatalf("legacy requirement: err %v bp %q", err, e.col("R-t-1", "bp"))
	}
	// An event the table does not list changes nothing.
	before := e.col("R-t-2", "bp")
	if _, err = fx.Transition(e.ctx, e.db, "R-t-2", blueprint.Event{Name: "check_pass"}); !errors.Is(err, blueprint.ErrNotApplicable) {
		t.Fatalf("check_pass in queued: %v", err)
	}
	if e.col("R-t-2", "bp") != before {
		t.Fatal("a rejected event changed the stored machine")
	}
	if _, err = fx.Transition(e.ctx, e.db, "R-t-9", blueprint.Event{Name: "draft_valid"}); !errors.Is(err, fx.ErrNoRequirement) {
		t.Fatalf("unknown requirement: %v", err)
	}
	// The flow cannot be changed after creation.
	err = e.db.Write(e.ctx, func(tx *sql.Tx) error {
		_, xerr := tx.Exec(`UPDATE requirements SET flow = 'legacy' WHERE id = 'R-t-2'`)
		return xerr
	})
	if err == nil || e.col("R-t-2", "flow") != "blueprint" {
		t.Fatalf("flow was changed: %v", err)
	}
}

// Requirements created before the flow existed keep running on the old tables
// and the old transition code while blueprint requirements are in flight.
func TestBlueprintLegacyDrainsAlongsideNew(t *testing.T) {
	e := newEnv(t)
	e.req("R-t-3", model.FlowLegacy)
	st := model.Step{ReqID: "R-t-3", Type: model.StepBuild, Goal: "goal", Acceptance: []string{"A1"},
		Touches: []string{"pipeline"}, State: model.StateRunning, Stage: model.StageCode}
	if err := state.InsertStep(e.ctx, e.db, e.clk, st); err != nil {
		t.Fatal(err)
	}
	e.req("R-t-4", model.FlowBlueprint)
	if _, err := fx.Transition(e.ctx, e.db, "R-t-4", blueprint.Event{Name: "draft_valid", Branch: "foreman/R-t-4"}); err != nil {
		t.Fatal(err)
	}
	eng := state.NewEngine(e.clk, state.Config{})
	out, err := eng.Transition(e.ctx, e.db, "R-t-3/S1", state.Event{Name: "session_silent", Detail: "went silent"})
	if err != nil || out.RowID != "S84" {
		t.Fatalf("legacy transition: %v %+v", err, out)
	}
	var m blueprint.Machine
	err = e.db.Read(e.ctx, func(tx *sql.Tx) (xerr error) { m, xerr = fx.Load(e.ctx, tx, "R-t-4"); return xerr })
	if err != nil || m.State != blueprint.Queued {
		t.Fatalf("blueprint requirement moved by legacy work: %q %v", m.State, err)
	}
}
