package notice

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/app/e2e/kit"
	. "github.com/andrewrong/foreman/internal/app/e2e/kit"
	"github.com/andrewrong/foreman/internal/pipeline/state"
	"github.com/andrewrong/foreman/internal/pipeline/state/blueprint"
	"github.com/andrewrong/foreman/internal/spec/model"
)

const (
	sampleReq    = "R-foreman-sandbox-903"
	sampleReason = "A1 needs Add(2, 3) == 6; protected TestAdd asserts 5"
)

// handoffRig is a requirement in checking with every repair round spent, handed
// off by one more failed check (the scrubbed sample of D-271), with the
// real notification path on the fake Telegram. The hand-off has been applied;
// the notice is recorded and not sent (D-290).
func handoffRig(t *testing.T) *remindRig {
	t.Helper()
	_, a, clk, cfg := worldWith(t, NewScriptQueue(t), 0)
	r := newRemindRigOn(t, a, clk, cfg)
	ctx := context.Background()
	req := model.Requirement{ID: sampleReq, Kind: model.KindFeature, Source: model.SourceOwner, Priority: model.P2, Flow: model.FlowBlueprint,
		SpecVersion: 1, Branch: "foreman/" + sampleReq, Hold: model.HoldNone, Status: model.StatusSubmitted, Size: model.SizeS,
		Spec: model.Spec{Title: "add Add", Goal: "Add adds two ints", Change: []string{"add.go"},
			Outcome: []model.Acceptance{{ID: "A1", EARS: "When Add(2, 3) is called the system shall return 5",
				Verify: model.VerifyTest, VerifyDetail: "go test ./...", SandboxOK: true}}}}
	if err := state.InsertRequirement(ctx, a.Stores.Work, req); err != nil {
		t.Fatal(err)
	}
	m := blueprint.New()
	m.State, m.Branch, m.RepairRounds, m.SessionIDs = blueprint.Checking, req.Branch, blueprint.RepairCap, []string{sampleReq + "-s1"}
	raw, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	sqlExec(t, a, `UPDATE requirements SET bp = '`+string(raw)+`' WHERE id = '`+sampleReq+`'`)
	if _, err := a.Sched.Drafts().Blueprint().Apply(ctx, sampleReq, blueprint.Event{Name: "check_fail", Detail: sampleReason}); err != nil {
		t.Fatal(err)
	}
	Query(t, a, `SELECT id FROM asks WHERE req_id = '`+sampleReq+`' AND status = 'open'`, &r.askID)
	r.pump = r.startNotify()
	return r
}

// TestBlueprintHandoffIsRecordedNotPushed: a hand-off stays in the queue and as
// an open ask for the development session, with the Chinese text naming the
// failure and the repair rounds and never the machine's event name, and nothing
// reaches Telegram but the one-line outcome of D-360, not at once and not as a
// reminder later (D-290, text of D-271).
func TestBlueprintHandoffIsRecordedNotPushed(t *testing.T) {
	t.Parallel()
	r := handoffRig(t)
	var pushed []TelegramMsg
	for _, d := range []time.Duration{5 * time.Second, 2 * time.Hour, 5 * time.Hour} {
		pushed = append(pushed, r.tick(d)...)
	}
	// D-454: a requirement-level hand-off goes to the requirement window, and the owner hears
	// of it once, as a one-line escalation after 2h; the long text and the ask stay recorded.
	if len(pushed) != 1 || !strings.HasPrefix(pushed[0].Text, sampleReq+" 「add Add」 checking 已转人工，交给foreman-sandbox 窗口 2 小时 仍无人处理：check 未通过") || !strings.Contains(pushed[0].Text, "〔目标：Add adds two ints〕") || strings.Count(pushed[0].Text, "\n") != 1 {
		t.Fatalf("Telegram got %+v, want the single outcome line with its action line (D-382)", pushed)
	}
	for _, want := range []string{sampleReason, "\n你要做的：自己看一眼；要重试发 foreman continue " + sampleReq} {
		if !strings.Contains(pushed[0].Text, want) {
			t.Errorf("outcome line lacks %q: %s", want, pushed[0].Text)
		}
	}
	var text string
	var open int
	Query(t, r.a, `SELECT message FROM notify_queue WHERE kind = 'handoff' AND req_id = '`+sampleReq+`' AND sent_at IS NULL AND failed_at IS NULL`, &text)
	Query(t, r.a, `SELECT COUNT(*) FROM asks WHERE req_id = '`+sampleReq+`' AND status = 'open'`, &open)
	if open != 1 {
		t.Errorf("%d open asks, want the hand-off ask", open)
	}
	for _, want := range []string{sampleReq + " 已转人工接手", sampleReason, "foreman continue " + sampleReq, "修复 2/2 轮"} {
		if !strings.Contains(text, want) {
			t.Errorf("recorded notice lacks %q:\n%s", want, text)
		}
	}
	for _, bad := range []string{"check_fail", "规划", "测试计划"} {
		if strings.Contains(text, bad) {
			t.Errorf("recorded notice still shows %q:\n%s", bad, text)
		}
	}
}

var _ = kit.ReqID

// test:handoff-answer-records-answerer (D-454 2, 5): the requirement window gets
// the hand-off, the owner is not told until 2h pass, and when the window answers
// with foreman answer the ledger holds who answered and why.
func TestHandoffAnswerRecordsAnswerer(t *testing.T) {
	t.Parallel()
	r := handoffRig(t)
	var notes, ledger int
	Query(t, r.a, `SELECT COUNT(*) FROM notify_queue WHERE kind = 'window_note' AND req_id = '`+sampleReq+`'`, &notes)
	Query(t, r.a, `SELECT COUNT(*) FROM handoffs WHERE req_id = '`+sampleReq+`' AND class = 'requirement' AND answered_at IS NULL`, &ledger)
	if notes != 1 || ledger != 1 {
		t.Fatalf("%d window notes, %d open ledger rows, want 1 and 1", notes, ledger)
	}
	if _, err := r.a.Answer(context.Background(), r.askID, "retry", "foreman-sandbox-window", "A1 reworded to 6"); err != nil {
		t.Fatal(err)
	}
	var by, why string
	Query(t, r.a, `SELECT answerer, reason FROM handoffs WHERE req_id = '`+sampleReq+`'`, &by, &why)
	if by != "foreman-sandbox-window" || why != "A1 reworded to 6" {
		t.Fatalf("ledger answerer %q reason %q", by, why)
	}
	if got := strings.Join(r.a.HealthLines(), "\n"); !strings.Contains(got, "交接 1 次") || !strings.Contains(got, "未处理 0") {
		t.Fatalf("status lines %q", got)
	}
}
