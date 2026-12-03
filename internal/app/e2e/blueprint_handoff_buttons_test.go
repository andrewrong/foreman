package e2e

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/app/e2e/kit"
	. "github.com/andrewrong/foreman/internal/app/e2e/kit"
	"github.com/andrewrong/foreman/internal/notify/ask"
	"github.com/andrewrong/foreman/internal/pipeline/state"
	"github.com/andrewrong/foreman/internal/pipeline/state/blueprint"
	"github.com/andrewrong/foreman/internal/spec/model"
)

const (
	sampleReq    = "R-foreman-sandbox-903"
	sampleReason = "A1 needs Add(2, 3) == 6; protected TestAdd asserts 5"
)

// handoffRig is a requirement stuck at test_planning after two plan rounds, then
// handed off by a third failed plan (the scrubbed sample of D-271), with the
// real notification path on the fake Telegram. The hand-off has been applied
// but nothing has been sent yet.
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
	m.State, m.Branch, m.Plan, m.AuthorSession = blueprint.TestPlanning, req.Branch, "pending", sampleReq+"-a1"
	m.Counters = map[string]int{"plan_rounds": 2}
	raw, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	sqlExec(t, a, `UPDATE requirements SET bp = '`+string(raw)+`' WHERE id = '`+sampleReq+`'`)
	if _, err := a.Sched.Drafts().Blueprint().Apply(ctx, sampleReq, blueprint.Event{Name: "plan_fail", Detail: sampleReason}); err != nil {
		t.Fatal(err)
	}
	Query(t, a, `SELECT id FROM asks WHERE req_id = '`+sampleReq+`' AND status = 'open'`, &r.askID)
	r.pump = r.startNotify()
	return r
}

// TestBlueprintHandoffFirstSendCarriesButtons: the owner gets ONE message for a
// hand-off, the hand-off text with the retry and drop buttons whose callback
// data is the one a reminder sends; no second plain notice or ask message
// follows (D-271).
func TestBlueprintHandoffFirstSendCarriesButtons(t *testing.T) {
	t.Parallel()
	r := handoffRig(t)
	got := r.tick(5 * time.Second)
	if len(got) != 1 {
		t.Fatalf("%d messages for the hand-off, want 1: %+v", len(got), got)
	}
	m := got[0]
	for _, want := range []string{sampleReq + " 已转人工接手", sampleReason, "foreman continue " + sampleReq} {
		if !strings.Contains(m.Text, want) {
			t.Errorf("message lacks %q:\n%s", want, m.Text)
		}
	}
	wantButtons := []string{ask.CallbackData(r.askID, "retry"), ask.CallbackData(r.askID, "drop")}
	if strings.Join(m.Buttons, ",") != strings.Join(wantButtons, ",") {
		t.Errorf("buttons %v, want %v", m.Buttons, wantButtons)
	}
	if more := r.tick(30 * time.Second); len(more) != 0 {
		t.Errorf("a second message follows the hand-off: %+v", more)
	}
}

// TestBlueprintHandoffTextIsChinese: a hand-off at the plan stage names the
// failure in Chinese, shows plan rounds instead of the coder's fix rounds and
// leaves out the head line when none is recorded (D-271).
func TestBlueprintHandoffTextIsChinese(t *testing.T) {
	t.Parallel()
	r := handoffRig(t)
	text := r.tick(5 * time.Second)[0].Text
	for _, want := range []string{"规划 2/2 轮", "测试计划未通过"} {
		if !strings.Contains(text, want) {
			t.Errorf("message lacks %q:\n%s", want, text)
		}
	}
	for _, bad := range []string{"plan_fail", "修复 0/2", "coder 共 0 回合", "head （未记录）"} {
		if strings.Contains(text, bad) {
			t.Errorf("message still shows %q:\n%s", bad, text)
		}
	}
}

// TestBlueprintHandoffReminderClockStartsAtSend: the ask counts as sent when the
// message goes out, so the first reminder is due ask_remind_every after that
// send, not after the hand-off was queued (D-271).
func TestBlueprintHandoffReminderClockStartsAtSend(t *testing.T) {
	t.Parallel()
	r := handoffRig(t)
	if got := r.tick(20 * time.Minute); len(got) != 1 { // queued 20 minutes ago, sent now
		t.Fatalf("%d messages at the first send, want 1", len(got))
	}
	if got := r.tick(59 * time.Minute); len(got) != 0 {
		t.Fatalf("reminder %v after the queueing but only 59 minutes after the send: %+v", 79*time.Minute, got)
	}
	got := reminders(r.tick(2 * time.Minute))
	if len(got) != 1 || !strings.Contains(got[0].Text, "第 1 次提醒") {
		t.Fatalf("reminder after the interval: %+v", got)
	}
	wantButtons := []string{ask.CallbackData(r.askID, "retry"), ask.CallbackData(r.askID, "drop")}
	if strings.Join(got[0].Buttons, ",") != strings.Join(wantButtons, ",") {
		t.Errorf("reminder buttons %v, want %v", got[0].Buttons, wantButtons)
	}
}

// TestBlueprintHandoffNoticeNotLostOrDoubledByRestart: a restart between queueing
// and sending neither loses the hand-off nor sends it twice, and a restart after
// the send does not send it again (D-271).
func TestBlueprintHandoffNoticeNotLostOrDoubledByRestart(t *testing.T) {
	t.Parallel()
	r := handoffRig(t)
	r.pump = r.startNotify() // restart before anything was sent
	got := r.tick(5 * time.Second)
	if len(got) != 1 || len(got[0].Buttons) != 2 {
		t.Fatalf("after a restart before the send: %+v", got)
	}
	r.pump = r.startNotify() // restart after the send
	if again := r.tick(10 * time.Minute); len(again) != 0 {
		t.Fatalf("the restarted daemon sent the hand-off again: %+v", again)
	}
	if n := len(r.tg.Sent()); n != 1 {
		t.Fatalf("%d messages in all, want 1", n)
	}
}

// TestBlueprintHandoffWithoutAskStaysPlain: when the ask is already closed by the
// time the notice goes out (the owner decided another way), the hand-off is sent
// as plain text, with no buttons (D-271).
func TestBlueprintHandoffWithoutAskStaysPlain(t *testing.T) {
	t.Parallel()
	r := handoffRig(t)
	sqlExec(t, r.a, `UPDATE asks SET status = 'moot' WHERE req_id = '`+sampleReq+`'`)
	got := r.tick(5 * time.Second)
	if len(got) != 1 || len(got[0].Buttons) != 0 || !strings.Contains(got[0].Text, sampleReason) {
		t.Fatalf("plain hand-off: %+v", got)
	}
}

// TestBlueprintHandoffPermanentFailureStillGetsReminderWithButtons: when Telegram
// refuses the hand-off message for good, the notice is marked failed and the
// ask's reminder, with the keyboard, still goes out once at failed_at +
// ask_remind_every, not at once and not never (D-271).
func TestBlueprintHandoffPermanentFailureStillGetsReminderWithButtons(t *testing.T) {
	t.Parallel()
	r := handoffRig(t)
	r.tg.Fail(400, "Bad Request: chat not found", 0)
	r.clk.Advance(20 * time.Minute)
	n, err := r.pump.Tick(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if n != 0 || len(r.tg.Sent()) != 0 {
		t.Fatalf("a refused hand-off counted as sent: tick=%d sent=%+v", n, r.tg.Sent())
	}
	if got := r.tick(59 * time.Minute); len(got) != 0 {
		t.Fatalf("reminder only 59 minutes after the failed send: %+v", got)
	}
	got := r.tick(2 * time.Minute)
	if len(got) != 1 || !strings.Contains(got[0].Text, "第 1 次提醒") || !strings.Contains(got[0].Text, sampleReason) {
		t.Fatalf("reminder after the interval: %+v", got)
	}
	wantButtons := []string{ask.CallbackData(r.askID, "retry"), ask.CallbackData(r.askID, "drop")}
	if strings.Join(got[0].Buttons, ",") != strings.Join(wantButtons, ",") {
		t.Errorf("reminder buttons %v, want %v", got[0].Buttons, wantButtons)
	}
	if more := r.tick(time.Minute); len(more) != 0 {
		t.Errorf("reminder sent twice: %+v", more)
	}
}

var _ = kit.ReqID
