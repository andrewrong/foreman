package e2e

import (
	"context"
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/app"
	. "github.com/andrewrong/foreman/internal/app/e2e/kit"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/harness/api"
	"github.com/andrewrong/foreman/internal/harness/scripted"
	"github.com/andrewrong/foreman/internal/pipeline/state"
	"github.com/andrewrong/foreman/internal/resource/ledger"
)

// worldWith is blueprintWorld with the coder's scripts picked per launch and
// the session turn limit set.
func worldWith(t *testing.T, q *ScriptQueue, maxTurns int) (*Fixture, *app.App, *clock.Fake, app.Config) {
	return worldModels(t, q, maxTurns, nil)
}

// worldModels is worldWith with some role models overridden.
func worldModels(t *testing.T, q *ScriptQueue, maxTurns int, models map[string]string) (*Fixture, *app.App, *clock.Fake, app.Config) {
	f := NewFixture(t)
	clk := clock.NewFake(time.Unix(1_800_000_000, 0))
	_, ghURL := NewFakeGitHub(t, func(branch string) string { return f.RemoteSHA("refs/heads/" + branch) })
	cfg := f.Config(clk, ghURL, func(string, state.Event, state.Outcome) {})
	cfg.ScriptFor, cfg.SessionMaxTurns = q.Pick, maxTurns
	cfg.Models = maps.Clone(cfg.Models)
	if cfg.Models == nil {
		cfg.Models = map[string]string{}
	}
	maps.Copy(cfg.Models, models)
	a, err := app.Compose(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.Close() })
	return f, a, clk, cfg
}

// outOfTurns is a coder that uses its turns without writing a result.
func outOfTurns(turns int, before ...scripted.Action) scripted.Script {
	return scripted.Script{Actions: append(before, scripted.Action{Say: "still working"},
		scripted.Action{Finish: &scripted.Finish{Turns: turns, Input: 10, Output: 2, Text: "out of turns"}})}
}

// resumed marks a script that only runs as a resumed session.
func resumed(s scripted.Script) scripted.Script { s.NeedResume = true; return s }

func bpField(t *testing.T, a *app.App, path string) (v string) {
	t.Helper()
	Query(t, a, `SELECT COALESCE(CAST(json_extract(bp, '`+path+`') AS TEXT), '') FROM requirements WHERE id = 'R-m1'`, &v)
	return v
}

// TestBlueprintMaxTurnsResumesSession: a coder that runs out of turns (its
// turns come from the usage line, no result.json) is continued as the same
// session line, and the second run really resumes the first one's session: the
// scripted harness refuses --resume when the transcript is not in its home
// (D-230). The segment's turns, not the result, tell max_turns from bad_result.
func TestBlueprintMaxTurnsResumesSession(t *testing.T) {
	t.Parallel()
	q := NewScriptQueue(t)
	q.Push(api.RoleCoder, outOfTurns(60))
	q.Push(api.RoleCoder, resumed(CoderCommits("implement Sum", OkFiles())))
	_, a, clk, _ := worldWith(t, q, 50)
	insertBlueprintReq(t, a)
	driveBlueprint(t, a, clk, 160, "done")
	if n := bpField(t, a, "$.session_ids"); n != `["R-m1-s1"]` {
		t.Errorf("session ids %s, want one session", n)
	}
	if bad := bpField(t, a, "$.counters.bad_result"); bad != "" && bad != "0" {
		t.Errorf("bad_result count %s: the second run did not resume", bad)
	}
	if turns := bpField(t, a, "$.turns"); turns != "62" {
		t.Errorf("cumulative turns %s, want 62 (60 + 2)", turns)
	}
	var coders int
	Query(t, a, `SELECT count(*) FROM runs WHERE req_id = 'R-m1' AND role = 'coder'`, &coders)
	if coders != 2 {
		t.Errorf("%d coder runs, want 2", coders)
	}
}

// TestBlueprintResumeNeedsSameModel: the coder continues the author's session
// only when both run the same model. Author opus then coder sonnet: the coder
// starts a fresh session (the scripted harness fails a coder that is handed
// --resume); both sonnet: it resumes, as before (D-273).
func TestBlueprintResumeNeedsSameModel(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		models map[string]string
		coder  func() scripted.Script
	}{
		{"other model starts fresh", map[string]string{"author": "opus", "coder": "sonnet"}, func() scripted.Script {
			s := CoderCommits("implement Sum", OkFiles())
			s.NeedFresh = true
			return s
		}},
		{"same model resumes", map[string]string{"author": "sonnet", "coder": "sonnet"}, func() scripted.Script {
			return resumed(CoderCommits("implement Sum", OkFiles()))
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			q := NewScriptQueue(t)
			q.Push(api.RoleCoder, tc.coder())
			_, a, clk, _ := worldModels(t, q, 0, tc.models)
			insertBlueprintReq(t, a)
			driveBlueprint(t, a, clk, 160, "done")
			if bad := bpField(t, a, "$.counters.bad_result"); bad != "" && bad != "0" {
				t.Errorf("bad_result count %s: the coder's session start did not match the models", bad)
			}
		})
	}
}

// TestBlueprintRestartKeepsLeaseAndSession: the daemon dies while the coder's
// session runs. The new daemon adopts the run's lease under the requirement
// (so it is settled when the run ends), ingests what the session left, and the
// continuation resumes the recorded session. The ledger ends empty.
func TestBlueprintRestartKeepsLeaseAndSession(t *testing.T) {
	t.Parallel()
	q := NewScriptQueue(t)
	root, err := os.MkdirTemp("/tmp", "bpr")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(root) })
	fifo := filepath.Join(root, "gate")
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Fatal(err)
	}
	q.Push(api.RoleCoder, outOfTurns(60, scripted.Action{Block: fifo}))
	q.Push(api.RoleCoder, resumed(CoderCommits("implement Sum", OkFiles())))
	_, a, clk, cfg := worldWith(t, q, 50)
	insertBlueprintReq(t, a)
	for i := 0; i < 40 && bpField(t, a, "$.state") != "coding"; i++ { // the plan stage runs first (D-247)
		clk.Advance(5 * time.Second)
		if _, err := a.Sched.Tick(context.Background()); err != nil {
			t.Fatal(err)
		}
		a.Sched.WaitSessions() // the plan session is a real process: wait for its exit, not for a tick count
	}
	if st := bpField(t, a, "$.state"); st != "coding" {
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
	driveBlueprint(t, b, clk, 160, "done")
	if bad := bpField(t, b, "$.counters.bad_result"); bad != "" && bad != "0" {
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
	acts := []scripted.Action{
		{Write: &scripted.Write{Path: "sum.go", Content: SumGo}},
		{Write: &scripted.Write{Path: "sum_test.go", Content: SumTst}},
		{Git: []string{"add", "-A"}},
		{Git: []string{"commit", "-q", "-m", "implement Sum"}},
		{Write: &scripted.Write{Path: "$RUN_DIR/l0-check.state", Content: `{"pass":false,"failed":["go vet"]}`}},
		{Write: &scripted.Write{Path: "$RUN_DIR/result.json", Content: `{"schema_version":1,"run_id":"{{RUN_ID}}","role":"coder","status":"ok","commits":["{{HEAD}}"],` +
			`"acceptance":[{"id":"A1","result":"pass","evidence":"go test"}],"l0_waiver":"go vet fails on generated code that this change does not touch"}`}},
		{Finish: &scripted.Finish{Turns: 2, Input: 10, Output: 2, Text: "done"}},
	}
	q.Push(api.RoleCoder, scripted.Script{Actions: acts})
	_, a, clk, _ := worldWith(t, q, 0)
	insertBlueprintReq(t, a)
	driveBlueprint(t, a, clk, 160, "done")
	raw := bpField(t, a, "$.waivers")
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
	f, a, clk, _ := worldWith(t, q, 0)
	insertBlueprintReq(t, a)
	driveBlueprint(t, a, clk, 10, "test_planning") // the first stage prepares the session repo from the remote (D-247)
	gone := f.Remote + ".away"
	if err := os.Rename(f.Remote, gone); err != nil { // the workspace cannot be prepared
		t.Fatal(err)
	}
	for i, want := range []string{"1", "2"} {
		clk.Advance(5 * time.Second)
		_, _ = a.Sched.Tick(context.Background())
		if st, errs := bpField(t, a, "$.state"), bpField(t, a, "$.errs"); st != "test_planning" || errs != want {
			t.Fatalf("after failing tick %d: state %s errs %s, want test_planning %s", i+1, st, errs, want)
		}
	}
	clk.Advance(5 * time.Second)
	_, _ = a.Sched.Tick(context.Background())
	if st, reason := bpField(t, a, "$.state"), bpField(t, a, "$.reason"); st != "waiting" || reason != "infra" {
		t.Fatalf("after the third error: state %s reason %s, want waiting infra", st, reason)
	}
	if n := bpField(t, a, "$.counters.infra"); n != "1" {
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
	q.Push(api.RoleCoder, outOfTurns(60))
	q.Push(api.RoleCoder, lost)
	fresh := CoderCommits("implement Sum", OkFiles())
	fresh.NeedFresh = true
	q.Push(api.RoleCoder, fresh)
	_, a, clk, _ := worldWith(t, q, 50)
	insertBlueprintReq(t, a)
	driveBlueprint(t, a, clk, 400, "done")
	if bad := bpField(t, a, "$.counters.bad_result"); bad != "" && bad != "0" {
		t.Errorf("bad_result count %s: a lost transcript was judged as the session's result", bad)
	}
	var coders int
	Query(t, a, `SELECT count(*) FROM runs WHERE req_id = 'R-m1' AND role = 'coder'`, &coders)
	if coders != 3 {
		t.Errorf("%d coder runs, want 3 (first, lost resume, fresh)", coders)
	}
}

// crashed is a coder that spent its turns and cost, then died with a non-zero
// exit and no result.json (what claude -p does on error_max_turns, D-251).
func crashed(turns int, cost float64) scripted.Script {
	one := 1
	return scripted.Script{Actions: []scripted.Action{{Say: "still working"},
		{Finish: &scripted.Finish{Turns: turns, CostUSD: cost, Input: 10, Output: 2, Text: "out of turns", IsError: true}},
		{Exit: &one}}}
}

// TestBlueprintMaxTurnsNonZeroExitIsMaxTurns: a coder that hits the turn cap
// and exits non-zero is max_turns (the session continues, no infra backoff),
// not an infra failure (D-251).
func TestBlueprintMaxTurnsNonZeroExitIsMaxTurns(t *testing.T) {
	t.Parallel()
	q := NewScriptQueue(t)
	q.Push(api.RoleCoder, crashed(61, 0.5))
	q.Push(api.RoleCoder, resumed(CoderCommits("implement Sum", OkFiles())))
	_, a, clk, _ := worldWith(t, q, 60)
	insertBlueprintReq(t, a)
	driveBlueprint(t, a, clk, 160, "done")
	if n := bpField(t, a, "$.counters.infra"); n != "" && n != "0" {
		t.Errorf("infra count %s: a max-turns exit was classed as infra", n)
	}
	if turns := bpField(t, a, "$.turns"); turns != "63" {
		t.Errorf("cumulative turns %s, want 63 (61 + 2)", turns)
	}
}

// TestBlueprintInfraWaitWithCostResumes: an infra failure whose run also cost
// money keeps the wait's due_at (the cost write must not rewrite it away), so
// the requirement retries when the fake clock passes the backoff (D-251).
func TestBlueprintInfraWaitWithCostResumes(t *testing.T) {
	t.Parallel()
	q := NewScriptQueue(t)
	q.Push(api.RoleCoder, crashed(3, 0.5))
	q.Push(api.RoleCoder, CoderCommits("implement Sum", OkFiles()))
	_, a, clk, _ := worldWith(t, q, 60)
	insertBlueprintReq(t, a)
	driveBlueprint(t, a, clk, 20, "waiting")
	if due := bpField(t, a, "$.due_at"); due == "" {
		t.Fatal("bp.due_at lost after the infra transition booked a cost")
	}
	driveBlueprint(t, a, clk, 160, "done")
}

// TestBlueprintWaitingWithoutDueResumes: a requirement already stuck in
// waiting/infra whose bp lost its due_at (the D-251 fault, before the fix) is
// treated as due: the next ticks resume it into its resume stage and a coder
// run is dispatched, with no manual database write (D-252).
func TestBlueprintWaitingWithoutDueResumes(t *testing.T) {
	t.Parallel()
	q := NewScriptQueue(t)
	q.Push(api.RoleCoder, CoderCommits("implement Sum", OkFiles()))
	_, a, clk, _ := worldWith(t, q, 60)
	insertBlueprintReq(t, a)
	sqlExec(t, a, `UPDATE requirements SET bp = json_object('state', 'waiting', 'reason', 'infra', 'branch', 'foreman/R-m1', 'resume_stage', 'queued', 'counters', json_object('infra', 1), 'cost_cap', 5, 'turn_ceiling', 100, 'cost_by_role', json_object('coder', 0.5))`)
	driveBlueprint(t, a, clk, 160, "done")
	var coders int
	Query(t, a, `SELECT count(*) FROM runs WHERE req_id = 'R-m1' AND role = 'coder'`, &coders)
	if coders != 1 {
		t.Errorf("%d coder runs, want 1 dispatched after the heal", coders)
	}
}
