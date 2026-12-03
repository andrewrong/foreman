package state

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/spec/model"
	"github.com/andrewrong/foreman/internal/store/sqlite"
)

// env is a real temp sqlite work.db with a fake clock and an Engine.
type env struct {
	t   *testing.T
	ctx context.Context
	db  *sqlite.DB
	clk *clock.Fake
	eng *Engine
}

func newEnv(t *testing.T) *env {
	t.Helper()
	clk := clock.NewFake(time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC))
	s, err := sqlite.Open(context.Background(), t.TempDir(), clk)
	if err != nil {
		t.Fatalf("open stores: %v", err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return &env{t: t, ctx: context.Background(), db: s.Work, clk: clk, eng: NewEngine(clk, Config{})}
}

func testSpec() model.Spec {
	return model.Spec{
		Title: "t", Goal: "g", Change: []string{"c"},
		Outcome: []model.Acceptance{{ID: "A1", EARS: "e", Verify: model.VerifyTest, VerifyDetail: "d", SandboxOK: true}},
	}
}

func (e *env) req(id string, mut ...func(*model.Requirement)) {
	e.t.Helper()
	r := model.Requirement{ID: id, Kind: model.KindFeature, Source: model.SourceOwner, Priority: model.P2,
		SpecVersion: 1, Spec: testSpec(), Branch: "foreman/" + id, Hold: model.HoldNone,
		Status: model.StatusSubmitted, Size: model.SizeS}
	for _, m := range mut {
		m(&r)
	}
	if err := InsertRequirement(e.ctx, e.db, r); err != nil {
		e.t.Fatalf("insert requirement: %v", err)
	}
}

func (e *env) read(q string, args []any, dst ...any) {
	e.t.Helper()
	err := e.db.Read(e.ctx, func(tx *sql.Tx) error { return tx.QueryRow(q, args...).Scan(dst...) })
	if err != nil {
		e.t.Fatalf("query %q: %v", q, err)
	}
}

func (e *env) exec(q string, args ...any) {
	e.t.Helper()
	err := e.db.Write(e.ctx, func(tx *sql.Tx) error { _, err := tx.Exec(q, args...); return err })
	if err != nil {
		e.t.Fatalf("exec %q: %v", q, err)
	}
}
