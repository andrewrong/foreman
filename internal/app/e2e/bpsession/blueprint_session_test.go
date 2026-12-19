package bpsession

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/app"
	. "github.com/andrewrong/foreman/internal/app/e2e/kit"
	"github.com/andrewrong/foreman/internal/testkit"

	"github.com/andrewrong/foreman/internal/harness/api"
	"github.com/andrewrong/foreman/internal/harness/scripted"
	"github.com/andrewrong/foreman/internal/resource/ledger"
)

// TestBlueprintMaxTurnsResumesSession: a coder that runs out of turns (its
// turns come from the usage line, no result.json) is continued as the same
// session line, and the second run really resumes the first one's session: the
// scripted harness refuses --resume when the transcript is not in its home
// (D-230). The segment's turns, not the result, tell max_turns from bad_result.
func TestBlueprintMaxTurnsResumesSession(t *testing.T) {
	t.Parallel()
	q := NewScriptQueue(t)
	q.Push(api.RoleCoder, OutOfTurns(60))
	q.Push(api.RoleCoder, Resumed(CoderCommits("implement Sum", OkFiles())))
	_, a, clk, _ := WorldWith(t, q, 50)
	InsertBlueprintReq(t, a)
	DriveBlueprint(t, a, clk, 160, "done")
	if n := BpField(t, a, "$.session_ids"); n != `["R-m1-s1"]` {
		t.Errorf("session ids %s, want one session", n)
	}
	if bad := BpField(t, a, "$.counters.bad_result"); bad != "" && bad != "0" {
		t.Errorf("bad_result count %s: the second run did not resume", bad)
	}
	if turns := BpField(t, a, "$.turns"); turns != "62" {
		t.Errorf("cumulative turns %s, want 62 (60 + 2)", turns)
	}
	var coders int
	Query(t, a, `SELECT count(*) FROM runs WHERE req_id = 'R-m1' AND role = 'coder'`, &coders)
	if coders != 2 {
		t.Errorf("%d coder runs, want 2", coders)
	}
}

// TestBlueprintRestartKeepsLeaseAndSession: the daemon dies while the coder's
// session runs. The new daemon adopts the run's lease under the requirement
// (so it is settled when the run ends), ingests what the session left, and the
// continuation resumes the recorded session. The ledger ends empty.
func TestBlueprintRestartKeepsLeaseAndSession(t *testing.T) {
	t.Parallel()
	q := NewScriptQueue(t)
	root, err := os.MkdirTemp(testkit.ShortRoot(), "bpr")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(root) })
	fifo := filepath.Join(root, "gate")
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Fatal(err)
	}
	q.Push(api.RoleCoder, OutOfTurns(60, scripted.Action{Block: fifo}))
	q.Push(api.RoleCoder, Resumed(CoderCommits("implement Sum", OkFiles())))
	_, a, clk, cfg := WorldWith(t, q, 50)
	InsertBlueprintReq(t, a)
	for i := 0; i < 40 && BpField(t, a, "$.state") != "coding"; i++ { // the plan stage runs first (D-247)
		clk.Advance(5 * time.Second)
		if _, err := a.Sched.Tick(context.Background()); err != nil {
			t.Fatal(err)
		}
		a.Sched.WaitSessions() // the plan session is a real process: wait for its exit, not for a tick count
	}
	if st := BpField(t, a, "$.state"); st != "coding" {
		t.Fatalf("blueprint state %s, want coding", st)
	}
	clk.Advance(5 * time.Second)
	if _, err := a.Sched.Tick(context.Background()); err != nil { // starts the session
		t.Fatal(err)
	}
	var status string
	Query(t, a, `SELECT status FROM runs WHERE role = 'coder'`, &status)
	if status != "running" {
		t.Fatalf("coder run %s, want running", status)
	}
	if err := a.Close(); err != nil { // the crash: no session killed, no lease settled
		t.Fatal(err)
	}
	w, err := os.OpenFile(fifo, os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	w.Close() // the orphaned session goes on and ends
	cfg.Ledger = ledger.New()
	b, err := app.Compose(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { b.Close() })
	DriveBlueprint(t, b, clk, 160, "done")
	if bad := BpField(t, b, "$.counters.bad_result"); bad != "" && bad != "0" {
		t.Errorf("bad_result count %s: the continuation did not resume the session", bad)
	}
	if open := cfg.Ledger.Open(); len(open) != 0 {
		t.Errorf("ledger not empty after the requirement merged: %+v", open)
	}

}

// TestBlueprintWaiverReachesTheMachine: a coder that leaves a failing L0 state
// and a waiver naming the failed command is accepted, and the waiver (with the
// failure it covers) is recorded on the machine (D-224 2, B20).
func TestBlueprintWaiverReachesTheMachine(t *testing.T) {
	t.Parallel()
	q := NewScriptQueue(t)
	acts := append(TestFirst("implement Sum", OkFiles()), []scripted.Action{
		{Write: &scripted.Write{Path: "$RUN_DIR/l0-check.state", Content: `{"pass":false,"failed":["go vet"]}`}},
		{Write: &scripted.Write{Path: "$RUN_DIR/result.json", Content: `{"schema_version":1,"run_id":"{{RUN_ID}}","role":"coder","status":"ok","commits":["{{HEAD}}"],` +
			`"acceptance":[{"id":"A1","result":"pass","evidence":"go test"}],"l0_waiver":"go vet fails on generated code that this change does not touch"}`}},
		{Finish: &scripted.Finish{Turns: 2, Input: 10, Output: 2, Text: "done"}},
	}...)
	q.Push(api.RoleCoder, scripted.Script{Actions: acts})
	_, a, clk, _ := WorldWith(t, q, 0)
	InsertBlueprintReq(t, a)
	DriveBlueprint(t, a, clk, 160, "done")
	raw := BpField(t, a, "$.waivers")
	var ws []struct {
		Commands []string
		Failed   []string
	}
	if err := json.Unmarshal([]byte(raw), &ws); err != nil || len(ws) != 1 || len(ws[0].Commands) != 1 || ws[0].Commands[0] != "go vet" {
		t.Errorf("recorded waivers %s (%v), want one naming go vet", raw, err)
	}
}

// TestBlueprintHandlerErrorsBecomeInfra: a stage handler that fails does not
// move the machine until the third error in a row, which becomes an infra
// event (backoff wait); the two before are only counted (B27).
func TestBlueprintHandlerErrorsBecomeInfra(t *testing.T) {
	t.Parallel()
	q := NewScriptQueue(t)
	q.Push(api.RoleCoder, CoderCommits("implement Sum", OkFiles()))
	f, a, clk, _ := WorldWith(t, q, 0)
	InsertBlueprintReq(t, a)
	DriveBlueprint(t, a, clk, 10, "coding")
	gone := f.Remote + ".away"
	if err := os.Rename(f.Remote, gone); err != nil { // the workspace cannot be prepared
		t.Fatal(err)
	}
	for i, want := range []string{"1", "2"} {
		clk.Advance(5 * time.Second)
		_, _ = a.Sched.Tick(context.Background())
		if st, errs := BpField(t, a, "$.state"), BpField(t, a, "$.errs"); st != "coding" || errs != want {
			t.Fatalf("after failing tick %d: state %s errs %s, want coding %s", i+1, st, errs, want)
		}
	}
	clk.Advance(5 * time.Second)
	_, _ = a.Sched.Tick(context.Background())
	if st, reason := BpField(t, a, "$.state"), BpField(t, a, "$.reason"); st != "waiting" || reason != "infra" {
		t.Fatalf("after the third error: state %s reason %s, want waiting infra", st, reason)
	}
	if n := BpField(t, a, "$.counters.infra"); n != "1" {
		t.Errorf("infra count %s, want 1", n)
	}
	if err := os.Rename(gone, f.Remote); err != nil {
		t.Fatal(err)
	}
}

// TestBlueprintLostTranscriptStartsFresh: when the harness cannot find the
// session it was asked to resume (claude: "No conversation found"), that is
// not the session's bad result: the record is dropped, the run ends as infra
// and the retry starts a fresh session which finishes the requirement (D-230).
func TestBlueprintLostTranscriptStartsFresh(t *testing.T) {
	t.Parallel()
	one := 1
	lost := scripted.Script{NeedResume: true, Actions: []scripted.Action{
		{Emit: json.RawMessage(`{"type":"result","subtype":"error_during_execution","is_error":true,"num_turns":0,"errors":["No conversation found with session ID: gone"]}`)},
		{Exit: &one}}}
	q := NewScriptQueue(t)
	q.Push(api.RoleCoder, OutOfTurns(60))
	q.Push(api.RoleCoder, lost)
	fresh := CoderCommits("implement Sum", OkFiles())
	fresh.NeedFresh = true
	q.Push(api.RoleCoder, fresh)
	_, a, clk, _ := WorldWith(t, q, 50)
	InsertBlueprintReq(t, a)
	DriveBlueprint(t, a, clk, 400, "done")
	if bad := BpField(t, a, "$.counters.bad_result"); bad != "" && bad != "0" {
		t.Errorf("bad_result count %s: a lost transcript was judged as the session's result", bad)
	}
	var coders int
	Query(t, a, `SELECT count(*) FROM runs WHERE req_id = 'R-m1' AND role = 'coder'`, &coders)
	if coders != 3 {
		t.Errorf("%d coder runs, want 3 (first, lost resume, fresh)", coders)
	}
}

// TestBlueprintMaxTurnsNonZeroExitIsMaxTurns: a coder that hits the turn cap
// and exits non-zero is max_turns (the session continues, no infra backoff),
// not an infra failure (D-251).
func TestBlueprintMaxTurnsNonZeroExitIsMaxTurns(t *testing.T) {
	t.Parallel()
	q := NewScriptQueue(t)
	q.Push(api.RoleCoder, Crashed(61, 0.5))
	q.Push(api.RoleCoder, Resumed(CoderCommits("implement Sum", OkFiles())))
	_, a, clk, _ := WorldWith(t, q, 60)
	InsertBlueprintReq(t, a)
	DriveBlueprint(t, a, clk, 160, "done")
	if n := BpField(t, a, "$.counters.infra"); n != "" && n != "0" {
		t.Errorf("infra count %s: a max-turns exit was classed as infra", n)
	}
	if turns := BpField(t, a, "$.turns"); turns != "63" {
		t.Errorf("cumulative turns %s, want 63 (61 + 2)", turns)
	}
}

// TestBlueprintInfraWaitWithCostResumes: an infra failure whose run also cost
// money keeps the wait's due_at (the cost write must not rewrite it away), so
// the requirement retries when the fake clock passes the backoff (D-251).
func TestBlueprintInfraWaitWithCostResumes(t *testing.T) {
	t.Parallel()
	q := NewScriptQueue(t)
	q.Push(api.RoleCoder, Crashed(3, 0.5))
	q.Push(api.RoleCoder, CoderCommits("implement Sum", OkFiles()))
	_, a, clk, _ := WorldWith(t, q, 60)
	InsertBlueprintReq(t, a)
	DriveBlueprint(t, a, clk, 20, "waiting")
	if due := BpField(t, a, "$.due_at"); due == "" {
		t.Fatal("bp.due_at lost after the infra transition booked a cost")
	}
	DriveBlueprint(t, a, clk, 160, "done")
}

// TestBlueprintWaitingWithoutDueResumes: a requirement already stuck in
// waiting/infra whose bp lost its due_at (the D-251 fault, before the fix) is
// treated as due: the next ticks resume it into its resume stage and a coder
// run is dispatched, with no manual database write (D-252).
func TestBlueprintWaitingWithoutDueResumes(t *testing.T) {
	t.Parallel()
	q := NewScriptQueue(t)
	q.Push(api.RoleCoder, CoderCommits("implement Sum", OkFiles()))
	_, a, clk, _ := WorldWith(t, q, 60)
	InsertBlueprintReq(t, a)
	SqlExec(t, a, `UPDATE requirements SET bp = json_object('state', 'waiting', 'reason', 'infra', 'branch', 'foreman/R-m1', 'resume_stage', 'queued', 'counters', json_object('infra', 1), 'cost_cap', 5, 'turn_ceiling', 100, 'cost_by_role', json_object('coder', 0.5))`)
	DriveBlueprint(t, a, clk, 160, "done")
	var coders int
	Query(t, a, `SELECT count(*) FROM runs WHERE req_id = 'R-m1' AND role = 'coder'`, &coders)
	if coders != 1 {
		t.Errorf("%d coder runs, want 1 dispatched after the heal", coders)
	}
}
