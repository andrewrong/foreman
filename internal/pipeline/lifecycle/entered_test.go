package lifecycle

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/pipeline/state/blueprint"
	"github.com/andrewrong/foreman/internal/pipeline/state/blueprint/fx"
)

// Cost bookkeeping rewrites bp too; it must not drop the entry time (a reviewing
// requirement gets its reviewer cost added while it waits).
func TestBlueprintEnteredAtSurvivesCostBookkeeping(t *testing.T) {
	t.Parallel()
	e := newBPEnv(t)
	ctx := context.Background()
	e.req("R-cost", "")
	if _, err := e.bp.Apply(ctx, "R-cost", blueprint.Event{Name: "draft_valid", Branch: "foreman/R-cost"}); err != nil {
		t.Fatal(err)
	}
	var before string
	e.scan(`SELECT COALESCE(json_extract(bp, '$.entered_at'), '') FROM requirements WHERE id = 'R-cost'`, &before)
	if before == "" {
		t.Fatal("entered_at not recorded")
	}
	err := e.bp.DB.Write(ctx, func(tx *sql.Tx) error { return fx.AddCost(ctx, tx, "R-cost", "coder", 1.5) })
	if err != nil {
		t.Fatal(err)
	}
	var after string
	e.scan(`SELECT COALESCE(json_extract(bp, '$.entered_at'), '') FROM requirements WHERE id = 'R-cost'`, &after)
	if after != before {
		t.Errorf("entered_at after AddCost = %q, want %q", after, before)
	}
}

// D-362 2: bp.entered_at is when the machine entered its current state. It is
// written with every applied event that changes the state and left alone by an
// event that keeps it (a CI extension is no progress), so a restarted foreman
// still knows how long a requirement has sat in ci_wait or merging.
func TestBlueprintEnteredAtPersistsStateChanges(t *testing.T) {
	t.Parallel()
	e := newBPEnv(t)
	ctx := context.Background()
	e.req("R-idle", "")
	entered := func() string {
		var s string
		e.scan(`SELECT COALESCE(json_extract(bp, '$.entered_at'), '') FROM requirements WHERE id = 'R-idle'`, &s)
		return s
	}
	at := func(d time.Duration) string { return e.clk.Now().Add(d).UTC().Format(timeLayout) }

	t0 := at(0)
	if _, err := e.bp.Apply(ctx, "R-idle", blueprint.Event{Name: "draft_valid", Branch: "foreman/R-idle"}); err != nil {
		t.Fatal(err)
	}
	if got := entered(); got != t0 {
		t.Fatalf("after draft_valid entered_at = %q, want %q", got, t0)
	}

	m := e.machine("R-idle")
	m.State = blueprint.CIWait
	e.seed("R-idle", m) // seed rewrites bp: put the entry time back
	e.exec(`UPDATE requirements SET bp = json_set(bp, '$.entered_at', ?) WHERE id = 'R-idle'`, t0)
	e.clk.Advance(10 * time.Minute)
	if _, err := e.bp.Apply(ctx, "R-idle", blueprint.Event{Name: "ci_progress"}); err != nil {
		t.Fatal(err)
	}
	if got := entered(); got != t0 {
		t.Errorf("a ci_progress that stays in ci_wait moved entered_at to %q, want %q", got, t0)
	}

	e.clk.Advance(10 * time.Minute)
	t2 := at(0)
	if _, err := e.bp.Apply(ctx, "R-idle", blueprint.Event{Name: "ci_pass"}); err != nil {
		t.Fatal(err)
	}
	if got := entered(); got != t2 {
		t.Errorf("after ci_pass entered_at = %q, want %q", got, t2)
	}
}
