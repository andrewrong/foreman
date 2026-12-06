package lifecycle

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/pipeline/state"
	"github.com/andrewrong/foreman/internal/pipeline/state/blueprint"
	"github.com/andrewrong/foreman/internal/pipeline/state/blueprint/fx"
	"github.com/andrewrong/foreman/internal/spec/model"
	"github.com/andrewrong/foreman/internal/store/sqlite"
)

type bpEnv struct {
	t      *testing.T
	dir    string
	clk    *clock.Fake
	stores *sqlite.Stores
	bp     *Blueprint
	head   string
}

func newBPEnv(t *testing.T) *bpEnv {
	t.Helper()
	e := &bpEnv{t: t, dir: filepath.Join(t.TempDir(), "db"), clk: clock.NewFake(time.Unix(1_800_000_000, 0)), head: "h1"}
	e.open()
	return e
}

func (e *bpEnv) open() {
	e.t.Helper()
	s, err := sqlite.Open(context.Background(), e.dir, e.clk)
	if err != nil {
		e.t.Fatal(err)
	}
	e.t.Cleanup(func() { s.Close() })
	e.stores = s
	e.bp = &Blueprint{DB: s.Work, Clock: e.clk, Head: func(context.Context, string) (string, error) { return e.head, nil }}
}

// restart closes the stores and opens them again over the same files.
func (e *bpEnv) restart() {
	e.t.Helper()
	if err := e.stores.Close(); err != nil {
		e.t.Fatal(err)
	}
	e.open()
}

func (e *bpEnv) req(id, spec string) {
	e.t.Helper()
	r := model.Requirement{ID: id, Kind: model.KindFeature, Source: model.SourceOwner, Priority: model.P2, SpecVersion: 1,
		Branch: "foreman/" + id, Hold: model.HoldNone, Status: model.StatusSubmitted, Size: model.SizeS, Flow: model.FlowBlueprint,
		Spec: model.Spec{Title: "t", Goal: "g", Change: []string{"c"},
			Outcome: []model.Acceptance{{ID: "A1", EARS: "e", Verify: model.VerifyTest, VerifyDetail: "d", SandboxOK: true}}}}
	if err := state.InsertRequirement(context.Background(), e.stores.Work, r); err != nil {
		e.t.Fatal(err)
	}
	if spec != "" {
		e.exec(`UPDATE requirements SET spec = ? WHERE id = ?`, spec, id)
	}
}

func (e *bpEnv) exec(q string, args ...any) {
	e.t.Helper()
	err := e.stores.Work.Write(context.Background(), func(tx *sql.Tx) error { _, err := tx.Exec(q, args...); return err })
	if err != nil {
		e.t.Fatalf("%s: %v", q, err)
	}
}

func (e *bpEnv) scan(q string, dst ...any) {
	e.t.Helper()
	err := e.stores.Work.Read(context.Background(), func(tx *sql.Tx) error { return tx.QueryRow(q).Scan(dst...) })
	if err != nil {
		e.t.Fatalf("%s: %v", q, err)
	}
}

func (e *bpEnv) machine(id string) blueprint.Machine {
	e.t.Helper()
	var m blueprint.Machine
	err := e.stores.Work.Read(context.Background(), func(tx *sql.Tx) (err error) { m, err = fx.Load(context.Background(), tx, id); return })
	if err != nil {
		e.t.Fatal(err)
	}
	return m
}

// seed stores m as the machine of the requirement, as a restart would find it.
func (e *bpEnv) seed(id string, m blueprint.Machine) {
	e.t.Helper()
	b, err := json.Marshal(m)
	if err != nil {
		e.t.Fatal(err)
	}
	e.exec(`UPDATE requirements SET bp = ? WHERE id = ?`, string(b), id)
}

// toCoding drives a fresh requirement to coding through the table.
func (e *bpEnv) toCoding(id string) {
	e.t.Helper()
	ctx := context.Background()
	for _, ev := range []blueprint.Event{{Name: "draft_valid", Branch: "foreman/" + id},
		{Name: "dispatch", DepsDone: true, LeaseOK: true, SessionID: id + "/c1"}} {
		if _, err := e.bp.Apply(ctx, id, ev); err != nil {
			e.t.Fatalf("%s: %v", ev.Name, err)
		}
	}
	if m := e.machine(id); m.State != blueprint.Coding {
		e.t.Fatalf("state %s, want coding", m.State)
	}
}

// A coder result with status=env_blocked reaches the machine as
// coder_env_blocked (EventOf of the stage's event): the requirement goes to
// hold_env with a Chinese ask that carries the command and error; the env
// counter moves, the repair rounds do not (D-223 2, B23).
func TestBlueprintEnvBlockedAsksOwner(t *testing.T) {
	t.Parallel()
	e := newBPEnv(t)
	e.req("R-p-1", "")
	e.toCoding("R-p-1")
	ev := EventOf(model.Event{Name: model.EventCoderEnvBlocked, Detail: "go test ./...: fork/exec /usr/bin/git: operation not permitted"})
	out, err := e.bp.Apply(context.Background(), "R-p-1", ev)
	if err != nil {
		t.Fatal(err)
	}
	m := e.machine("R-p-1")
	if out.RowID != "B23" || m.State != blueprint.HoldEnv || m.Counters["env_blocks"] != 1 || m.RepairRounds != 0 || !m.OpenAsk {
		t.Fatalf("row %s, machine %+v", out.RowID, m)
	}
	var what, h, opts string
	e.scan(`SELECT what, h_item, options FROM asks WHERE req_id = 'R-p-1' AND status = 'open'`, &what, &h, &opts)
	for _, want := range []string{"运行环境受阻", "第 1/3 次", "operation not permitted", "go test ./..."} {
		if !strings.Contains(what, want) {
			t.Errorf("ask text %q lacks %q", what, want)
		}
	}
	if h != "H7" || !strings.Contains(opts, `"resume"`) {
		t.Errorf("ask item %s options %s", h, opts)
	}
}

// A requirement whose spend is far above twice the cap still leaves hold_cost
// on raise (D-283): the ask names the real new cap, the stored cap exceeds the
// spend, the stage resumes and the ask closes.
func TestBlueprintRaiseAboveSpent(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	e := newBPEnv(t)
	e.req("R-p-7", "")
	m := blueprint.New()
	m.State, m.Branch, m.NextSession = blueprint.Queued, "foreman/R-p-7", "continue"
	m.CostByRole = map[string]float64{"coder": 10.0, "intake": 0.3}
	m.CostRaises = 1 // D-299: the first breach is raised by itself, this one is the second
	e.seed("R-p-7", m)
	if _, err := e.bp.Apply(ctx, "R-p-7", blueprint.Event{Name: "dispatch", DepsDone: true, LeaseOK: true, SessionID: "s"}); err != nil {
		t.Fatal(err)
	}
	if got := e.machine("R-p-7"); got.State != blueprint.HoldCost {
		t.Fatalf("state %s, want hold_cost", got.State)
	}
	var id, changes, opts string
	e.scan(`SELECT id, changes, options FROM asks WHERE req_id = 'R-p-7' AND status = 'open'`, &id, &changes, &opts)
	for _, s := range []string{changes, opts} {
		if !strings.Contains(s, "$15.30") {
			t.Errorf("ask text %q lacks the real new cap $15.30", s)
		}
	}
	if err := e.bp.OwnerAnswer(ctx, "R-p-7", id, "raise"); err != nil {
		t.Fatal(err)
	}
	got := e.machine("R-p-7")
	if got.State == blueprint.HoldCost || got.OpenAsk || got.CostCap != 15.30 || got.CostCap <= got.CostTotal() {
		t.Fatalf("after raise: %+v", got)
	}
	var st string
	e.scan(`SELECT status FROM asks WHERE id = '`+id+`'`, &st)
	if st != "answered" {
		t.Fatalf("ask status %s", st)
	}
}

// The owner's Chinese asks carry the reason and the counts; a tap on the
// option moves the machine and closes the ask in one transaction: continue
// restarts, raise lifts the cost cap above the spend, drop ends the requirement.
func TestBlueprintOwnerAnswers(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	e := newBPEnv(t)
	e.req("R-p-2", "")
	m := blueprint.New()
	m.State, m.RepairRounds, m.Turns, m.NextSession, m.Branch = blueprint.Queued, 1, 57, "continue", "foreman/R-p-2"
	m.CostByRole = map[string]float64{"coder": 5.4, "intake": 0.3}
	m.CostRaises = 1 // D-299: the first breach is raised by itself, this one is the second
	e.seed("R-p-2", m)
	if _, err := e.bp.Apply(ctx, "R-p-2", blueprint.Event{Name: "owner_continue"}); !errors.Is(err, blueprint.ErrNotApplicable) {
		t.Fatalf("owner_continue from queued: %v", err)
	}
	if err := e.bp.OwnerAnswer(ctx, "R-p-2", "Q-p-9", "raise"); err == nil {
		t.Fatal("answer to an unknown ask accepted")
	}
	if _, err := e.bp.Apply(ctx, "R-p-2", blueprint.Event{Name: "dispatch", DepsDone: true, LeaseOK: true, SessionID: "s"}); err != nil {
		t.Fatal(err)
	}
	var id, what, rec string
	e.scan(`SELECT id, what, recommended FROM asks WHERE req_id = 'R-p-2' AND status = 'open'`, &id, &what, &rec)
	for _, want := range []string{"费用熔断", "$5.70", "$5.00", "修复轮 1/2"} {
		if !strings.Contains(what, want) {
			t.Errorf("cost ask %q lacks %q", what, want)
		}
	}
	if err := e.bp.OwnerAnswer(ctx, "R-p-2", id, "resume"); err == nil {
		t.Fatal("an option the ask does not offer was accepted")
	}
	if err := e.bp.OwnerAnswer(ctx, "R-p-2", id, "raise"); err != nil {
		t.Fatal(err)
	}
	if got := e.machine("R-p-2"); got.State != blueprint.Queued || got.CostCap != 10.70 || got.OpenAsk {
		t.Fatalf("after raise: %+v", got)
	}
	var st, ans string
	e.scan(`SELECT status, answer FROM asks WHERE id = '`+id+`'`, &st, &ans)
	if st != "answered" || ans != "raise" {
		t.Fatalf("ask %s %s", st, ans)
	}
	if err := e.bp.OwnerAnswer(ctx, "R-p-2", id, "raise"); err == nil {
		t.Fatal("a closed ask was answered twice")
	}

	// hold_review: the ask names the reason and counts; continue restarts the reviewer.
	e.req("R-p-3", "")
	r := blueprint.New()
	r.State, r.RepairRounds, r.Branch = blueprint.Reviewing, 1, "foreman/R-p-3"
	r.Counters = map[string]int{"bad_result": 2}
	e.seed("R-p-3", r)
	if _, err := e.bp.Apply(ctx, "R-p-3", blueprint.Event{Name: "bad_result", Detail: "reviewer wrote prose"}); err != nil {
		t.Fatal(err)
	}
	e.scan(`SELECT id, what FROM asks WHERE req_id = 'R-p-3' AND status = 'open'`, &id, &what)
	if !strings.Contains(what, "评审结果无效") || !strings.Contains(what, "修复轮 1/2") {
		t.Fatalf("review ask: %s", what)
	}
	if err := e.bp.OwnerAnswer(ctx, "R-p-3", id, "resume"); err != nil {
		t.Fatal(err)
	}
	if got := e.machine("R-p-3"); got.State != blueprint.Reviewing || got.Counters["bad_result"] != 0 {
		t.Fatalf("after continue: %+v", got)
	}

	// hold_env: drop ends the requirement.
	e.req("R-p-4", "")
	e.toCoding("R-p-4")
	if _, err := e.bp.Apply(ctx, "R-p-4", blueprint.Event{Name: "coder_env_blocked", Detail: "no network"}); err != nil {
		t.Fatal(err)
	}
	e.scan(`SELECT id FROM asks WHERE req_id = 'R-p-4' AND status = 'open'`, &id)
	if err := e.bp.OwnerAnswer(ctx, "R-p-4", id, "drop"); err != nil {
		t.Fatal(err)
	}
	if got := e.machine("R-p-4"); got.State != blueprint.Dropped || !strings.Contains(got.DropReason, id) {
		t.Fatalf("after drop: %+v", got)
	}
}

// A hand-off tells the owner, in Chinese, what was done, what failed and the
// failure output as it came (D-223 4); foreman continue is refused until the
// branch head has moved, then the requirement is back in checking with its
// repair rounds still spent.
func TestBlueprintHandoffMessageContent(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	e := newBPEnv(t)
	e.req("R-p-5", "")
	m := blueprint.New()
	m.State, m.Branch, m.Turns, m.RepairRounds = blueprint.Checking, "foreman/R-p-5", 63, 2
	m.CostByRole = map[string]float64{"coder": 2.5, "reviewer": 0.5}
	m.HandoffHead = "" // set by the row
	m.Signatures = []string{"sigA"}
	e.seed("R-p-5", m)
	output := "--- FAIL: TestMin (0.00s)\n    calc_test.go:12: got 3, want 2\nFAIL"
	if _, err := e.bp.Apply(ctx, "R-p-5", blueprint.Event{Name: "check_fail", Signature: "sigB", Head: "h1", Detail: output}); err != nil {
		t.Fatal(err)
	}
	if got := e.machine("R-p-5"); got.State != blueprint.HandedOff {
		t.Fatalf("state %s, want handed_off", got.State)
	}
	var kind, msg string
	e.scan(`SELECT kind, message FROM notify_queue WHERE req_id = 'R-p-5'`, &kind, &msg)
	for _, want := range []string{"R-p-5 已转人工接手", "foreman/R-p-5", "h1", "63 回合", "修复 2/2 轮", "$3.00", "check 未通过", output, "foreman continue R-p-5"} {
		if !strings.Contains(msg, want) {
			t.Errorf("hand-off message lacks %q:\n%s", want, msg)
		}
	}
	var asks int
	e.scan(`SELECT count(*) FROM asks WHERE req_id = 'R-p-5' AND status = 'open' AND options LIKE '%"retry"%'`, &asks)
	if asks != 1 {
		t.Fatalf("the hand-off carries %d retry asks, want 1", asks)
	}
	e.head = "h2"
	line, err := e.bp.Continue(ctx, "R-p-5")
	if err != nil || !strings.Contains(line, "checking") {
		t.Fatalf("continue: %q %v", line, err)
	}
	if got := e.machine("R-p-5"); got.State != blueprint.Checking || got.RepairRounds != 2 || !got.PostHandoff {
		t.Fatalf("after continue: %+v", got)
	}
	e.scan(`SELECT count(*) FROM asks WHERE req_id = 'R-p-5' AND status = 'open'`, &asks)
	if asks != 0 {
		t.Fatalf("%d asks stay open after the continue", asks)
	}
}

// Every non-terminal state survives a restart: the machine read back from a
// reopened database is the one that was stored, and the owner can still drop
// the requirement from it (B99); asks and notices stay where they were.
func TestBlueprintRestartResumesEveryState(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	e := newBPEnv(t)
	holds := map[string]string{blueprint.HoldTurns: "turns", blueprint.HoldCost: "cost", blueprint.HoldReview: "review", blueprint.HoldEnv: "env", blueprint.HoldGuardrail: "guardrail"}
	var ids []string
	want := map[string]blueprint.Machine{}
	for i, st := range []string{blueprint.Queued, blueprint.Coding, blueprint.Checking, blueprint.Reviewing, blueprint.CIWait, blueprint.Merging,
		blueprint.Waiting, blueprint.HoldTurns, blueprint.HoldCost, blueprint.HoldReview, blueprint.HoldEnv, blueprint.HoldGuardrail, blueprint.HandedOff} {
		id := "R-p-" + strconv.Itoa(100+i)
		e.req(id, "")
		m := blueprint.New()
		m.State, m.Branch, m.Turns, m.RepairRounds, m.NextSession = st, "foreman/"+id, 10+i, i%3, "continue"
		m.CostByRole = map[string]float64{"coder": 1.25}
		m.Counters = map[string]int{"infra": 1}
		if h := holds[st]; h != "" {
			m.Hold, m.OpenAsk, m.ResumeStage = h, true, blueprint.Queued
		}
		if st == blueprint.Waiting {
			m.Reason, m.ResumeStage = "quota", blueprint.Queued
		}
		e.seed(id, m)
		ids, want[id] = append(ids, id), e.machine(id)
	}
	e.restart()
	for _, id := range ids {
		got := e.machine(id)
		gb, _ := json.Marshal(got)
		wb, _ := json.Marshal(want[id])
		if string(gb) != string(wb) {
			t.Errorf("%s: after restart %s, stored %s", id, gb, wb)
		}
		if _, err := e.bp.Apply(ctx, id, blueprint.Event{Name: "owner_drop", Reason: "after restart"}); err != nil {
			t.Errorf("%s (%s): drop after restart: %v", id, got.State, err)
			continue
		}
		if g := e.machine(id); g.State != blueprint.Dropped {
			t.Errorf("%s: %s after drop", id, g.State)
		}
	}
}

// A requirement records what the statistics need: the draft's sizing (kind,
// layers, estimated lines, large) from intake and the machine's turns, repair
// rounds, waivers and cost per role (D-223 7).
func TestBlueprintStatsRecorded(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	e := newBPEnv(t)
	e.req("R-p-6", `{"title":"t","sizing":{"kind":"behavior","layers":2,"est_lines":520,"large":true}}`)
	m := blueprint.New()
	m.State, m.Turns, m.RepairRounds = blueprint.Reviewing, 88, 1
	m.CostByRole = map[string]float64{"coder": 3.1, "reviewer": 0.9, "intake": 0.2}
	m.Waivers = []blueprint.Waiver{{Commands: []string{"make lint"}, Reason: "make lint: tool missing"}}
	e.seed("R-p-6", m)
	e.restart()
	s, err := e.bp.Stats(ctx, "R-p-6")
	if err != nil {
		t.Fatal(err)
	}
	if s.Kind != "behavior" || s.Layers != 2 || s.EstLines != 520 || !s.Large || s.Turns != 88 || s.RepairRounds != 1 || s.Waivers != 1 || s.Cost < 4.19 || s.Cost > 4.21 {
		t.Fatalf("stats %+v", s)
	}
	for _, want := range []string{"behavior/2 层/约 520 行", "coder 88 回合", "修复 1 轮", "豁免 1 条", "$4.20", "coder $3.10"} {
		if !strings.Contains(s.Line(), want) {
			t.Errorf("stats line %q lacks %q", s.Line(), want)
		}
	}
}

// A blueprint requirement whose machine is done (B70 leaves status as it was)
// with all pull requests merged loses its session repo; a live one keeps it.
// Every applied event also persists the machine's deadline as bp.due_at, which
// is what a restarted executor reads.
func TestBlueprintCleanupAfterMergedAndDeadlinePersisted(t *testing.T) {
	t.Parallel()
	e := newBPEnv(t)
	ctx := context.Background()
	e.req("R-live", "")
	e.req("R-done", "")
	for _, id := range []string{"R-live", "R-done"} {
		e.exec(`UPDATE requirements SET status = 'draft' WHERE id = ?`, id) // B70 leaves a blueprint requirement's status alone
		e.exec(`UPDATE requirements SET session_repo = ?, session_repo_state = 'active' WHERE id = ?`, "/s/"+id, id)
		e.exec(`INSERT INTO pull_requests (req_id, number, head_branch, state) VALUES (?, 1, ?, 'merged')`, id, "foreman/"+id)
	}
	if _, err := e.bp.Apply(ctx, "R-live", blueprint.Event{Name: "draft_valid", Branch: "foreman/R-live"}); err != nil {
		t.Fatal(err)
	}
	var due string
	e.scan(`SELECT COALESCE(json_extract(bp, '$.due_at'), '') FROM requirements WHERE id = 'R-live'`, &due)
	if want := e.clk.Now().Add(time.Hour).UTC().Format(timeLayout); due != want {
		t.Errorf("bp.due_at = %q, want %q (queued bound)", due, want)
	}
	m := e.machine("R-done")
	m.State = blueprint.Done
	e.seed("R-done", m)

	c := &recCleaner{}
	if !CleanMerged(ctx, e.stores.Work, func(string) Cleaner { return c }, func(f string, a ...any) { t.Logf(f, a...) }, 10) {
		t.Fatal("nothing was cleaned")
	}
	if got := strings.Join(c.calls, " "); got != "repo:/s/R-done" {
		t.Errorf("calls %q, want only the done requirement's repo", got)
	}
}

func TestBlueprintCleanupWaitsForMachineDone(t *testing.T) {
	t.Parallel()
	e := newBPEnv(t)
	ctx := context.Background()
	e.req("R-merging", "")
	// A blueprint requirement stores status submitted; its PR is merged but
	// the machine has not reached done (B70): the repo must stay.
	e.exec(`UPDATE requirements SET status = 'submitted', session_repo = '/s/R-merging', session_repo_state = 'active' WHERE id = 'R-merging'`)
	e.exec(`INSERT INTO pull_requests (req_id, number, head_branch, state) VALUES ('R-merging', 1, 'foreman/R-merging', 'merged')`)
	c := &recCleaner{}
	if CleanMerged(ctx, e.stores.Work, func(string) Cleaner { return c }, func(f string, a ...any) { t.Logf(f, a...) }, 10) {
		t.Errorf("cleaned early: %v", c.calls)
	}
}

// D-243: the retry button of a hand-off (an answer "retry" to its ask) starts a
// fresh repair round when the branch head did not move; the open check finding
// stays so the repair coder sees the failure.
func TestBlueprintHandoffRetryWithoutPush(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	e := newBPEnv(t)
	e.req("R-p-6", "")
	m := blueprint.New()
	m.State, m.Branch, m.RepairRounds = blueprint.Checking, "foreman/R-p-6", 2
	m.SessionIDs = []string{"s1", "s2"}
	e.seed("R-p-6", m)
	if _, err := e.bp.Apply(ctx, "R-p-6", blueprint.Event{Name: "check_fail", Signature: "sigB", Head: "h1", Detail: "privguard: rule x"}); err != nil {
		t.Fatal(err)
	}
	var id string
	e.scan(`SELECT id FROM asks WHERE req_id = 'R-p-6' AND status = 'open'`, &id)
	e.head = "h1" // untouched
	if err := e.bp.OwnerAnswer(ctx, "R-p-6", id, "retry"); err != nil {
		t.Fatal(err)
	}
	got := e.machine("R-p-6")
	if got.State != blueprint.Queued || got.RepairRounds != 1 || got.PostHandoff || got.NextSession != "repair" {
		t.Fatalf("after the retry button: %+v", got)
	}
	var open int
	e.scan(`SELECT count(*) FROM findings WHERE status = 'open' AND kind = 'check'`, &open)
	if open != 1 {
		t.Fatalf("%d open check findings, want the failure kept for the coder", open)
	}
}

// A hand-off after a review that asked for changes tells the owner the
// reviewer's items (redacted), not the note about how they were shortened
// (D-244: R-optdesk-76 showed only "truncated finding 0 problem 306→300").
func TestBlueprintHandoffTellsReviewReason(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	e := newBPEnv(t)
	e.req("R-p-6", "")
	m := blueprint.New()
	m.State, m.Branch, m.RepairRounds = blueprint.Reviewing, "foreman/R-p-6", 2
	e.seed("R-p-6", m)
	ev := blueprint.Event{Name: "review_changes", Signature: "sigR", Head: "h1", Detail: "truncated finding 0 problem 306→300",
		Findings: []blueprint.Finding{{Severity: "blocking", Path: "calc.go", Line: 7, Problem: "Min returns the wrong value", CloseWhen: "Min is fixed"}}}
	if _, err := e.bp.Apply(ctx, "R-p-6", ev); err != nil {
		t.Fatal(err)
	}
	var msg string
	e.scan(`SELECT message FROM notify_queue WHERE req_id = 'R-p-6'`, &msg)
	if !strings.Contains(msg, "calc.go:7 Min returns the wrong value") || strings.Contains(msg, "truncated finding") {
		t.Errorf("hand-off message does not carry the reviewer's items:\n%s", msg)
	}
	var n int
	e.scan(`SELECT count(*) FROM findings WHERE req_id = 'R-p-6' AND kind = 'review' AND status = 'open'`, &n)
	if n != 1 {
		t.Errorf("%d open review findings after the hand-off, want 1", n)
	}
}

// A needs_action hand-off (D-266) carries no head of its own: the hand-off
// records the branch head of that moment, so a retry on the same head is B101
// (a fresh repair round), not B97 (repair_rounds=cap, task 334); a head that
// really moved still goes to checking through B97.
func TestBlueprintNeedsActionHandoffRecordsHead(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, head, row string
		rounds          int
		post            bool
		state           string
	}{
		{"unchanged", "h1", "B101", 1, false, blueprint.Queued},
		{"moved", "h2", "B97", blueprint.RepairCap, true, blueprint.Checking},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			e := newBPEnv(t)
			e.req("R-p-7", "")
			m := blueprint.New()
			m.State, m.Branch, m.Plan = blueprint.CIWait, "foreman/R-p-7", "done"
			m.SessionIDs = []string{"s1"}
			e.seed("R-p-7", m)
			if _, err := e.bp.Apply(ctx, "R-p-7", blueprint.Event{Name: "needs_action", Detail: "GitHub 403"}); err != nil {
				t.Fatal(err)
			}
			if got := e.machine("R-p-7"); got.State != blueprint.HandedOff || got.HandoffHead != "h1" {
				t.Fatalf("after needs_action: state %s handoff_head %q, want handed_off at h1", got.State, got.HandoffHead)
			}
			e.head = tc.head
			if _, err := e.bp.Continue(ctx, "R-p-7"); err != nil {
				t.Fatal(err)
			}
			got := e.machine("R-p-7")
			if got.State != tc.state || got.RepairRounds != tc.rounds || got.PostHandoff != tc.post {
				t.Fatalf("after continue (%s): state %s repair_rounds %d post_handoff %v", tc.row, got.State, got.RepairRounds, got.PostHandoff)
			}
		})
	}
}
