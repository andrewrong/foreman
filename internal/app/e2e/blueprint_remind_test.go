package e2e

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/app"
	. "github.com/andrewrong/foreman/internal/app/e2e/kit"
	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/config/schema"
	"github.com/andrewrong/foreman/internal/notify/ask"
)

// remindRig is a blueprint requirement handed off by the privacy gate (the
// hand-off ask is open) with the real notification path on a fake Telegram:
// ask.Pump, telegram sender, the answerer of a tap. Every tick of the pump is
// preceded by a clock step, so the fake Bot API's one-message-per-second rule
// holds without a wait.
type remindRig struct {
	t     *testing.T
	a     *app.App
	cfg   app.Config
	clk   *clock.Fake
	tg    *FakeTelegram
	pump  *ask.Pump
	askID string
	mu    sync.Mutex
	every time.Duration
}

func newRemindRig(t *testing.T) *remindRig {
	a, _, step, clk, cfg := retryWorldFull(t)
	r := newRemindRigOn(t, a, clk, cfg)
	step("handed_off", 200)
	Query(t, a, `SELECT id FROM asks WHERE req_id = 'R-m1' AND status = 'open'`, &r.askID)
	r.pump = r.startNotify()
	return r
}

// newRemindRigOn wires the fake Telegram and the live notify settings into cfg
// and returns a rig whose pump is not started yet.
func newRemindRigOn(t *testing.T, a *app.App, clk *clock.Fake, cfg app.Config) *remindRig {
	r := &remindRig{t: t, a: a, cfg: cfg, clk: clk, every: time.Hour}
	r.tg = NewFakeTelegram(t, clk)
	r.tg.Configure(t, &r.cfg)
	r.cfg.NotifyLive = func() schema.Notify {
		r.mu.Lock()
		defer r.mu.Unlock()
		return schema.Notify{ChatID: r.tg.Chat, AskRemindEvery: schema.Duration(r.every)}
	}
	return r
}

// startNotify builds the notification path as the daemon does at start; calling
// it again is a restart (the database is the only thing that survives).
func (r *remindRig) startNotify() *ask.Pump {
	n, _, err := r.a.SetupNotify(r.cfg)
	if err != nil || n == nil {
		r.t.Fatalf("notification is off: %v", err)
	}
	return n.Pump()
}

func (r *remindRig) setEvery(d time.Duration) { r.mu.Lock(); r.every = d; r.mu.Unlock() }

// tick moves the clock by d and runs one pump tick; it returns the messages
// that tick sent.
func (r *remindRig) tick(d time.Duration) []TelegramMsg {
	r.t.Helper()
	before := len(r.tg.Sent())
	r.clk.Advance(d)
	if _, err := r.pump.Tick(context.Background()); err != nil {
		r.t.Fatalf("pump tick: %v", err)
	}
	return r.tg.Sent()[before:]
}

func reminders(msgs []TelegramMsg) (out []TelegramMsg) {
	for _, m := range msgs {
		if strings.Contains(m.Text, "次提醒") {
			out = append(out, m)
		}
	}
	return out
}

// answer is a tap on option of the ask message, through the answerer the
// Telegram poller uses.
func (r *remindRig) answer(askID, option string) (ask.Result, error) {
	an := ask.Answerer{Store: ask.Store{DB: r.a.Stores.Work, Clock: r.clk}, Deliver: func(ctx context.Context, req, id, opt string) error {
		return r.a.Sched.Drafts().Blueprint().OwnerAnswer(ctx, req, id, opt)
	}}
	return an.Answer(context.Background(), askID, option)
}

// TestBlueprintAskReminderFires: an unanswered hand-off ask is sent again every
// interval of the clock: not before it, then with the same buttons, the real
// failure reason and the count of the reminder, again and again (D-265).
func TestBlueprintAskReminderFires(t *testing.T) {
	t.Parallel()
	r := newRemindRig(t)
	if first := r.tick(5 * time.Second); len(reminders(first)) != 0 { // the hand-off notice goes out; no reminder yet
		t.Fatalf("a reminder before the interval: %+v", first)
	}
	if got := r.tick(58 * time.Minute); len(got) != 0 {
		t.Fatalf("a message before the interval passed: %+v", got)
	}
	got := reminders(r.tick(3 * time.Minute))
	if len(got) != 1 {
		t.Fatalf("%d reminders after the interval, want 1", len(got))
	}
	m := got[0]
	if !strings.Contains(m.Text, "第 1 次提醒") {
		t.Errorf("reminder lacks the count:\n%s", m.Text)
	}
	for _, want := range []string{"失败原因", "privguard"} {
		if !strings.Contains(m.Text, want) {
			t.Errorf("reminder lacks the failure reason %q:\n%s", want, m.Text)
		}
	}
	wantButtons := []string{ask.CallbackData(r.askID, "retry"), ask.CallbackData(r.askID, "drop")}
	if strings.Join(m.Buttons, ",") != strings.Join(wantButtons, ",") {
		t.Errorf("reminder buttons %v, want %v", m.Buttons, wantButtons)
	}
	if again := r.tick(30 * time.Minute); len(reminders(again)) != 0 {
		t.Fatalf("second reminder only %v after the first", 30*time.Minute)
	}
	second := reminders(r.tick(31 * time.Minute))
	if len(second) != 1 || !strings.Contains(second[0].Text, "第 2 次提醒") {
		t.Fatalf("reminder after the second interval: %+v", second)
	}
}

// TestBlueprintAskReminderStopsAfterAnswer: once the owner answers, no more
// reminders come, and a tap on an older copy of the ask is a no-op that says so
// in Chinese (D-265).
func TestBlueprintAskReminderStopsAfterAnswer(t *testing.T) {
	t.Parallel()
	r := newRemindRig(t)
	r.tick(5 * time.Second)
	if got := reminders(r.tick(time.Hour + time.Minute)); len(got) != 1 {
		t.Fatalf("%d reminders, want 1", len(got))
	}
	if got := reminders(r.tick(time.Hour)); len(got) != 1 {
		t.Fatalf("%d reminders while unanswered, want 1", len(got))
	}
	res, err := r.answer(r.askID, "drop") // a tap on the newest copy
	if err != nil || res.Stale {
		t.Fatalf("first tap: %+v, %v", res, err)
	}
	// D-261: a drop tells the owner once that the requirement was cancelled; no reminder follows.
	if got := r.tick(5 * time.Hour); len(reminders(got)) != 0 || len(got) > 1 {
		t.Fatalf("messages after the answer: %+v", got)
	}
	res, err = r.answer(r.askID, "retry") // a tap on an older copy, after the answer
	if err != nil || !res.Stale {
		t.Fatalf("tap on an older copy: %+v, %v (want stale)", res, err)
	}
	for _, want := range []string{"已处理", "放弃该需求"} {
		if !strings.Contains(res.Summary(), want) {
			t.Errorf("reply %q lacks %q", res.Summary(), want)
		}
	}
	if got := bpField(t, r.a, "$.state"); got != "dropped" {
		t.Errorf("state %q after the stale tap, want dropped and unchanged", got)
	}
}

// TestBlueprintAskReminderStopsWhenLeftHandedOff: a requirement that left
// handed_off by `foreman continue` has its ask closed and gets no reminder.
func TestBlueprintAskReminderStopsWhenLeftHandedOff(t *testing.T) {
	t.Parallel()
	r := newRemindRig(t)
	r.tick(5 * time.Second)
	if _, err := r.a.Resume(context.Background(), "R-m1"); err != nil {
		t.Fatal(err)
	}
	if got := reminders(r.tick(3 * time.Hour)); len(got) != 0 {
		t.Fatalf("reminders after the requirement left handed_off: %+v", got)
	}
}

// TestBlueprintAskReminderSurvivesRestart: the time and count of the last
// reminder are in the database, so a restarted daemon neither sends the same
// reminder again nor starts counting from 1 (D-265).
func TestBlueprintAskReminderSurvivesRestart(t *testing.T) {
	t.Parallel()
	r := newRemindRig(t)
	r.tick(5 * time.Second)
	if got := reminders(r.tick(time.Hour + time.Minute)); len(got) != 1 {
		t.Fatalf("%d reminders, want 1", len(got))
	}
	r.pump = r.startNotify() // restart
	if got := r.tick(10 * time.Minute); len(got) != 0 {
		t.Fatalf("the restarted daemon sent again: %+v", got)
	}
	got := reminders(r.tick(51 * time.Minute))
	if len(got) != 1 || !strings.Contains(got[0].Text, "第 2 次提醒") {
		t.Fatalf("reminder after the restart: %+v", got)
	}
	var n int
	Query(t, r.a, `SELECT remind_count FROM asks WHERE id = '`+r.askID+`'`, &n)
	if n != 2 {
		t.Errorf("remind_count %d, want 2", n)
	}
}

// TestBlueprintAskReminderIntervalIsLive: the interval is read from the
// reloaded configuration on every tick, not baked in at start (D-265).
func TestBlueprintAskReminderIntervalIsLive(t *testing.T) {
	t.Parallel()
	r := newRemindRig(t)
	r.tick(5 * time.Second)
	if got := reminders(r.tick(time.Hour + time.Minute)); len(got) != 1 {
		t.Fatalf("%d reminders, want 1", len(got))
	}
	r.setEvery(3 * time.Hour)
	if got := r.tick(2 * time.Hour); len(got) != 0 {
		t.Fatalf("reminder after 2h with a 3h interval: %+v", got)
	}
	if got := reminders(r.tick(61 * time.Minute)); len(got) != 1 {
		t.Fatalf("%d reminders after the longer interval, want 1", len(got))
	}
	r.setEvery(0) // off
	if got := r.tick(10 * time.Hour); len(got) != 0 {
		t.Fatalf("reminder with the interval 0: %+v", got)
	}
}
