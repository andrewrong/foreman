package chattest

import (
	"context"
	"database/sql"
	"encoding/json"
	"testing"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/pipeline/bpapply"
	"github.com/andrewrong/foreman/internal/pipeline/state"
	"github.com/andrewrong/foreman/internal/pipeline/state/blueprint"
	"github.com/andrewrong/foreman/internal/spec/model"
	"github.com/andrewrong/foreman/internal/store/sqlite"
)

// SubmittedReq is a submitted size-s requirement with one acceptance.
func SubmittedReq(id string) model.Requirement {
	return model.Requirement{ID: id, Kind: model.KindFeature, Source: model.SourceOwner, Priority: model.P2,
		SpecVersion: 1, Branch: "foreman/" + id, Hold: model.HoldNone, Status: model.StatusSubmitted, Size: model.SizeS,
		Spec: model.Spec{Title: "t", Goal: "g", Change: []string{"c"},
			Outcome: []model.Acceptance{{ID: "A1", EARS: "e", Verify: model.VerifyTest, VerifyDetail: "d", SandboxOK: true}}}}
}

// BPAsk makes blueprint requirement id and drives it to hold_cost, which opens
// an owner ask (H4, cost) with a drop option; it returns the ask id and the blueprint that
// answers it (the real lifecycle code, as the daemon reaches it).
func BPAsk(t *testing.T, db *sqlite.DB, clk *clock.Fake, id string) (string, *bpapply.Blueprint) {
	t.Helper()
	ctx := context.Background()
	r := SubmittedReq(id)
	r.Flow = model.FlowBlueprint
	InsertReq(t, db, r)
	bp := &bpapply.Blueprint{DB: db, Clock: clk, Head: func(context.Context, string) (string, error) { return "h1", nil }}
	m := blueprint.New()
	m.State, m.RepairRounds, m.Turns, m.NextSession, m.Branch = blueprint.Queued, 1, 57, "continue", "foreman/"+id
	m.CostByRole = map[string]float64{"coder": 5.4, "intake": 0.3}
	m.CostRaises = 1 // D-299: the first breach is raised by itself, this one is the second
	raw, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	Exec(t, db, `UPDATE requirements SET bp = ? WHERE id = ?`, string(raw), id)
	// dispatch finds the cost over the cap and opens the H4 ask
	if _, err := bp.Apply(ctx, id, blueprint.Event{Name: "dispatch", DepsDone: true, LeaseOK: true, SessionID: id + "/c1"}); err != nil {
		t.Fatal(err)
	}
	var askID string
	Scan(t, db, `SELECT id FROM asks WHERE req_id = ? AND status = 'open'`, []any{id}, &askID)
	return askID, bp
}

// BPState is the blueprint state of requirement id.
func BPState(t *testing.T, db *sqlite.DB, id string) (st string) {
	t.Helper()
	Scan(t, db, `SELECT COALESCE(json_extract(bp, '$.state'), '') FROM requirements WHERE id = ?`, []any{id}, &st)
	return st
}

// Exec runs one write statement on db and fails the test when it errors.
func Exec(t *testing.T, db *sqlite.DB, q string, args ...any) {
	t.Helper()
	err := db.Write(context.Background(), func(tx *sql.Tx) error { _, err := tx.Exec(q, args...); return err })
	if err != nil {
		t.Fatal(err)
	}
}

// Scan reads one row of q from db into dest and fails the test when it errors.
func Scan(t *testing.T, db *sqlite.DB, q string, args []any, dest ...any) {
	t.Helper()
	err := db.Read(context.Background(), func(tx *sql.Tx) error { return tx.QueryRow(q, args...).Scan(dest...) })
	if err != nil {
		t.Fatal(err)
	}
}

// InsertReq stores req through the sanctioned writer (C-01) and fails the test on error.
func InsertReq(t *testing.T, db *sqlite.DB, req model.Requirement) {
	t.Helper()
	if err := state.InsertRequirement(context.Background(), db, req); err != nil {
		t.Fatal(err)
	}
}
