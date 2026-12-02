package loop

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/pipeline/state"
	"github.com/andrewrong/foreman/internal/report/digest"
	. "github.com/andrewrong/foreman/internal/report/runrecord"
	"github.com/andrewrong/foreman/internal/spec/model"
	"github.com/andrewrong/foreman/internal/store/sqlite"
)

// The run record (D-194) over real stores. They live with the scenario tests
// because seeding requirements and steps goes through the state package, which
// the report package may not import.

type runRig struct {
	t   *testing.T
	clk *clock.Fake
	st  *sqlite.Stores
	rec *Recorder
	n   int
}

func newRunRig(t *testing.T) *runRig {
	t.Helper()
	clk := clock.NewFake(time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC))
	st, err := sqlite.Open(context.Background(), t.TempDir(), clk)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return &runRig{t: t, clk: clk, st: st, rec: &Recorder{DB: st.Work, Clock: clk}}
}

func (r *runRig) exec(q string, args ...any) {
	r.t.Helper()
	err := r.st.Work.Write(context.Background(), func(tx *sql.Tx) error {
		_, err := tx.ExecContext(context.Background(), q, args...)
		return err
	})
	if err != nil {
		r.t.Fatalf("%s: %v", q, err)
	}
}

// req seeds a submitted requirement with one build step; prState and dropped
// say how it ended ("" for neither).
func (r *runRig) req(id, prState, dropped string) {
	r.seed(id, prState, dropped, model.StatusSubmitted)
}

func (r *runRig) seed(id, prState, dropped string, status model.ReqStatus) {
	r.t.Helper()
	ctx := context.Background()
	q := model.Requirement{ID: id, Kind: model.KindFeature, Source: model.SourceOwner, Priority: model.P2, SpecVersion: 1,
		Spec: model.Spec{Title: "t", Goal: "g", Change: []string{"c"},
			Outcome: []model.Acceptance{{ID: "A1", EARS: "e", Verify: model.VerifyTest, VerifyDetail: "d", SandboxOK: true}}},
		Branch: "foreman/" + id, Hold: model.HoldNone, Status: status, Size: model.SizeS, DroppedReason: dropped}
	if err := state.InsertRequirement(ctx, r.st.Work, q); err != nil {
		r.t.Fatal(err)
	}
	if status == model.StatusSubmitted {
		st := model.Step{ReqID: id, Type: model.StepBuild, Goal: "g", Acceptance: []string{"A1"}, Touches: []string{"pipeline"},
			State: model.StateDone, Stage: model.StageReview}
		if err := state.InsertStep(ctx, r.st.Work, r.clk, st); err != nil {
			r.t.Fatal(err)
		}
	}
	if dropped != "" {
		r.exec(`UPDATE requirements SET dropped_reason = ? WHERE id = ?`, dropped, id)
	}
	if prState != "" {
		r.exec(`INSERT INTO pull_requests (req_id, head_branch, state) VALUES (?, 'b', ?)`, id, prState)
	}
}

// run seeds one ended Run of a step, minutes after the base time.
func (r *runRig) run(req, role string, startMin, endMin int, usd float64) {
	r.t.Helper()
	r.n++
	base := time.Date(2026, 11, 30, 0, 0, 0, 0, time.UTC)
	r.exec(`INSERT INTO runs (id, req_id, step_id, role, status, spec_version, dir, config_rev, started_at, ended_at, outcome, usage)
		VALUES (?, ?, ?, ?, 'ended', 1, '/r', 1, ?, ?, 'ok', ?)`, fmt.Sprintf("r%d", r.n), req, req+"/S1", role,
		base.Add(time.Duration(startMin)*time.Minute).Format(time.RFC3339), base.Add(time.Duration(endMin)*time.Minute).Format(time.RFC3339),
		fmt.Sprintf(`{"cost_usd": %v}`, usd))
}

func (r *runRig) sweep() int {
	r.t.Helper()
	n, err := r.rec.Sweep(context.Background())
	if err != nil {
		r.t.Fatalf("sweep: %v", err)
	}
	return n
}

func (r *runRig) record(req string) Record {
	r.t.Helper()
	var x Record
	var fin string
	err := r.st.Work.Read(context.Background(), func(tx *sql.Tx) error {
		return tx.QueryRowContext(context.Background(), `SELECT outcome, finished_at, total_seconds, retries, first_ci, interventions, cost_usd
			FROM run_records WHERE req_id = ?`, req).Scan(&x.Outcome, &fin, &x.TotalSeconds, &x.Retries, &x.FirstCI, &x.Interventions, &x.CostUSD)
	})
	if err != nil {
		r.t.Fatalf("record of %s: %v", req, err)
	}
	x.Req = req
	x.FinishedAt, _ = time.Parse(time.RFC3339, fin)
	return x
}

// test:run-record-written-once-per-finished-requirement
func TestRunRecordWrittenOncePerFinishedRequirement(t *testing.T) {
	r := newRunRig(t)
	r.req("R-d-1", "merged", "")
	r.req("R-d-2", "closed", "owner dropped")
	r.req("R-d-3", "open", "") // still running
	r.seed("R-d-4", "", "", model.StatusDraft)
	if n := r.sweep(); n != 2 {
		t.Fatalf("first sweep wrote %d records, want 2", n)
	}
	r.clk.Advance(time.Hour)
	if n := r.sweep(); n != 0 {
		t.Fatalf("second sweep wrote %d records, want 0", n)
	}
	if got := r.record("R-d-1"); got.Outcome != "merged" || !got.FinishedAt.Equal(time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)) {
		t.Fatalf("record of the merged requirement: %+v (a later sweep must not rewrite it)", got)
	}
	if got := r.record("R-d-2"); got.Outcome != "dropped" {
		t.Fatalf("outcome %q, want dropped", got.Outcome)
	}
	r.exec(`UPDATE pull_requests SET state = 'merged' WHERE req_id = 'R-d-3'`)
	if n := r.sweep(); n != 1 {
		t.Fatalf("sweep after the merge wrote %d records, want 1", n)
	}
}

// test:run-record-fields
func TestRunRecordFields(t *testing.T) {
	r := newRunRig(t)
	r.req("R-d-1", "merged", "")
	r.run("R-d-1", "coder", 0, 10, 1.5)
	r.run("R-d-1", "coder", 20, 30, 0.5)
	r.run("R-d-1", "diagnoser", 40, 60, 1)
	r.run("R-d-1", "reviewer", 62, 65, 0.25)
	r.exec(`UPDATE pull_requests SET first_ci = 'fail' WHERE req_id = 'R-d-1'`)
	r.exec(`INSERT INTO owner_actions (req_id, kind, detail, at) VALUES ('R-d-1', 'resume', 'backoff', '2026-11-30T01:00:00Z')`)
	r.exec(`INSERT INTO owner_actions (req_id, kind, detail, at) VALUES ('R-d-1', 'answer', 'a1', '2026-11-30T02:00:00Z')`)
	r.sweep()
	got := r.record("R-d-1")
	if got.TotalSeconds != 65*60 || got.Retries != 2 || got.FirstCI != "fail" || got.Interventions != 2 || got.CostUSD != 3.25 {
		t.Fatalf("record = %+v, want total 3900s, 2 retries, first CI fail, 2 interventions, cost 3.25", got)
	}
	var steps string
	err := r.st.Work.Read(context.Background(), func(tx *sql.Tx) error {
		return tx.QueryRowContext(context.Background(), `SELECT steps FROM run_records WHERE req_id = 'R-d-1'`).Scan(&steps)
	})
	if err != nil || !strings.Contains(steps, `"step":"R-d-1/S1"`) || !strings.Contains(steps, `"seconds":3900`) || !strings.Contains(steps, `"runs":4`) {
		t.Fatalf("per-step span missing: %s (%v)", steps, err)
	}
	r.req("R-d-2", "", "owner dropped")
	r.sweep()
	if got := r.record("R-d-2"); got.FirstCI != "none" || got.Interventions != 0 {
		t.Fatalf("a requirement without CI or owner action: %+v", got)
	}
}

// test:owner-actions-leave-traces
func TestOwnerActionsLeaveTraces(t *testing.T) {
	r := newRunRig(t)
	r.req("R-d-1", "", "cancelled by the development session")
	for _, a := range []struct{ kind, detail string }{{ActionFor("resume"), "a1"}, {ActionFor("other"), "a2"}, {ActionFor("drop"), "a3"}} {
		if err := RecordAction(context.Background(), r.st.Work, r.clk, "R-d-1", a.kind, a.detail); err != nil {
			t.Fatal(err)
		}
	}
	r.sweep()
	if got := r.record("R-d-1"); got.Interventions != 3 || got.Outcome != "cancelled" {
		t.Fatalf("record = %+v, want 3 interventions and outcome cancelled", got)
	}
}

type fakeNoter struct {
	calls [][]Fact
	kinds []string
	err   error
}

func (f *fakeNoter) Note(_ context.Context, kind string, facts []Fact) (string, error) {
	if f.err != nil {
		return "", f.err
	}
	f.kinds = append(f.kinds, kind)
	f.calls = append(f.calls, facts)
	return fmt.Sprintf("proposal for %s over %d requirements", kind, len(facts)), nil
}

func (r *runRig) notes() (rows int, reqs map[string]string) {
	r.t.Helper()
	reqs = map[string]string{}
	err := r.st.Work.Read(context.Background(), func(tx *sql.Tx) error {
		q, err := tx.QueryContext(context.Background(), `SELECT kind, reqs FROM run_notes`)
		if err != nil {
			return err
		}
		defer q.Close()
		for q.Next() {
			var k, v string
			if err := q.Scan(&k, &v); err != nil {
				return err
			}
			reqs[k] = v
			rows++
		}
		return q.Err()
	})
	if err != nil {
		r.t.Fatal(err)
	}
	return rows, reqs
}

// test:run-notes-capped-and-merged
func TestRunNotesCappedAndMerged(t *testing.T) {
	r := newRunRig(t)
	fn := &fakeNoter{}
	r.rec.Noter = fn
	// A and B fail CI first (merged into one note); C needed the owner; D has
	// both a CI failure and an intervention but is mentioned once; E is clean.
	for _, id := range []string{"R-d-1", "R-d-2", "R-d-3", "R-d-4", "R-d-5"} {
		r.req(id, "merged", "")
	}
	r.exec(`UPDATE pull_requests SET first_ci = 'fail' WHERE req_id IN ('R-d-1', 'R-d-2', 'R-d-4')`)
	r.exec(`INSERT INTO owner_actions (req_id, kind, detail, at) VALUES ('R-d-3', 'answer', 'a', '2026-11-30T01:00:00Z'), ('R-d-4', 'answer', 'a', '2026-11-30T01:00:00Z')`)
	r.sweep()
	rows, reqs := r.notes()
	if rows != 2 || len(fn.calls) != 2 || fn.kinds[0] != KindCIFirstFail || len(fn.calls[0]) != 3 {
		t.Fatalf("notes = %d rows, noter calls %v: want 2 notes, the CI one over 3 requirements", rows, fn.kinds)
	}
	if strings.Contains(reqs[KindManual], "R-d-4") || !strings.Contains(reqs[KindCIFirstFail], "R-d-4") || strings.Contains(reqs[KindCIFirstFail], "R-d-5") {
		t.Fatalf("each requirement must be in at most one note, clean ones in none: %v", reqs)
	}
	if n := r.sweep(); n != 0 || len(fn.calls) != 2 {
		t.Fatalf("a second sweep asked the model again (%d calls)", len(fn.calls))
	}
	// A later failure of the same kind on the same day merges into its row.
	r.req("R-d-6", "merged", "")
	r.exec(`UPDATE pull_requests SET first_ci = 'fail' WHERE req_id = 'R-d-6'`)
	r.sweep()
	if rows, reqs = r.notes(); rows != 2 || !strings.Contains(reqs[KindCIFirstFail], "R-d-6") || len(fn.calls[2]) != 4 {
		t.Fatalf("same kind, same day must merge: %d rows %v, last call %d facts", rows, reqs, len(fn.calls[2]))
	}
	// Once the day's note is in the digest, a new one of that kind waits for tomorrow.
	r.exec(`UPDATE run_notes SET reported = 1`)
	r.req("R-d-7", "merged", "")
	r.exec(`UPDATE pull_requests SET first_ci = 'fail' WHERE req_id = 'R-d-7'`)
	r.sweep()
	if rows, _ = r.notes(); rows != 2 {
		t.Fatalf("a reported note must not be rewritten: %d rows", rows)
	}
	r.clk.Advance(24 * time.Hour)
	r.sweep()
	if rows, _ = r.notes(); rows != 3 {
		t.Fatalf("the deferred requirement got no note the next day: %d rows", rows)
	}
}

func TestRunNotesModelFailureAndAbsence(t *testing.T) {
	r := newRunRig(t)
	r.req("R-d-1", "merged", "")
	r.exec(`UPDATE pull_requests SET first_ci = 'fail' WHERE req_id = 'R-d-1'`)
	r.sweep() // no Noter: records only
	if rows, _ := r.notes(); rows != 0 {
		t.Fatalf("no Noter, but %d notes", rows)
	}
	fn := &fakeNoter{err: errors.New("quota")}
	r.rec.Noter = fn
	r.sweep()
	r.clk.Advance(time.Minute)
	r.sweep() // inside the back-off
	fn.err = nil
	r.clk.Advance(11 * time.Minute)
	r.sweep()
	if rows, _ := r.notes(); rows != 1 || len(fn.calls) != 1 {
		t.Fatalf("a failed model call must be retried later: %d notes, %d calls", rows, len(fn.calls))
	}
}

// test:digest-reports-run-record-numbers (D-194 4): from the entry point
// (Tick at 09:00) with real stores, the digest shows yesterday's finished
// requirements with the owner's two numbers and the unreported proposals, and
// marks the proposals reported only once the message was sent.
func TestDigestReportsRunRecordNumbers(t *testing.T) {
	r := newRunRig(t)
	loc := time.FixedZone("project", 8*3600)
	for i, ci := range []string{"pass", "pass", "fail"} {
		id := fmt.Sprintf("R-d-%d", i+1)
		r.req(id, "merged", "")
		r.exec(`UPDATE pull_requests SET first_ci = ? WHERE req_id = ?`, ci, id)
	}
	r.exec(`INSERT INTO owner_actions (req_id, kind, detail, at) VALUES ('R-d-3', 'answer', 'a1', '2026-12-01T01:00:00Z')`)
	r.rec.Loc = loc
	r.rec.Noter = &fakeNoter{}
	r.sweep() // 18:00 local, 2026-12-01
	var sent []string
	d := &digest.Digester{Work: r.st.Work, Global: r.st.Global, Clock: r.clk, Loc: loc, Projects: []string{"d"},
		Runs: r.rec.Section, Send: func(_ context.Context, text string) error { sent = append(sent, text); return nil }}
	tick := func() bool {
		t.Helper()
		ok, err := d.Tick(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		return ok
	}
	r.clk.Advance(15 * time.Hour) // 09:00 local, 2026-12-02
	if !tick() || len(sent) != 1 {
		t.Fatalf("digest not sent (%d)", len(sent))
	}
	for _, want := range []string{"需求记录", "昨日结束 3 个", "人工介入 1 次", "首轮 CI 通过 2 / 3 个", "建议（首轮 CI 失败）：proposal for ci_first_fail"} {
		if !strings.Contains(sent[0], want) {
			t.Errorf("digest lacks %q:\n%s", want, sent[0])
		}
	}
	r.clk.Advance(24 * time.Hour)
	if !tick() || strings.Contains(sent[1], "建议") {
		t.Fatalf("a reported proposal was repeated:\n%v", sent)
	}
}
