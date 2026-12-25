package notice

import (
	"context"
	"runtime"
	"strings"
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
}

func newRemindRig(t *testing.T) *remindRig {
	a, _, step, clk, cfg := RetryWorldFull(t)
	r := newRemindRigOn(t, a, clk, cfg)
	step("handed_off", 200)
	Query(t, a, `SELECT id FROM asks WHERE req_id = 'R-m1' AND status = 'open'`, &r.askID)
	r.pump = r.startNotify()
	return r
}

// newRemindRigOn wires the fake Telegram and the live notify settings into cfg
// and returns a rig whose pump is not started yet.
func newRemindRigOn(t *testing.T, a *app.App, clk *clock.Fake, cfg app.Config) *remindRig {
	r := &remindRig{t: t, a: a, cfg: cfg, clk: clk}
	r.tg = NewFakeTelegram(t, clk)
	r.tg.Configure(t, &r.cfg)
	r.cfg.Notify.HandoffEscalateAfter = schema.Duration(2 * time.Hour) // D-454
	r.cfg.NotifyLive = func() schema.Notify {
		return schema.Notify{ChatID: r.tg.Chat}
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

// tick moves the clock by d and runs one pump tick; it returns the messages
// that tick sent. A tick that sends several messages waits on the sender's
// one-per-second pacing, so the fake clock keeps stepping until it is done.
func (r *remindRig) tick(d time.Duration) []TelegramMsg {
	r.t.Helper()
	before := len(r.tg.Sent())
	r.clk.Advance(d)
	r.a.TickStalls(context.Background(), r.cfg) // the daemon loop's stall tick: hand-off escalation (D-454)
	errc := make(chan error, 1)
	go func() { _, err := r.pump.Tick(context.Background()); errc <- err }()
	for done := false; !done; {
		select {
		case err := <-errc:
			if err != nil {
				r.t.Fatalf("pump tick: %v", err)
			}
			done = true
		default:
			r.clk.AdvanceToNext(2 * time.Second)
			runtime.Gosched()
		}
	}
	return r.tg.Sent()[before:]
}

// answer is a tap on option of the ask message, through the answerer the
// Telegram poller uses.
func (r *remindRig) answer(askID, option string) (ask.Result, error) {
	an := ask.Answerer{Store: ask.Store{DB: r.a.Stores.Work, Clock: r.clk}, Deliver: func(ctx context.Context, req, id, opt string) error {
		return r.a.Sched.Drafts().Blueprint().OwnerAnswer(ctx, req, id, opt)
	}}
	return an.Answer(context.Background(), askID, option)
}

// TestBlueprintStaleTapSaysHandled: a tap on an older copy of an ask the owner
// already answered is a no-op that says so in Chinese and leaves the state
// alone (D-265 reply text, kept by D-290).
func TestBlueprintStaleTapSaysHandled(t *testing.T) {
	t.Parallel()
	r := newRemindRig(t)
	res, err := r.answer(r.askID, "drop")
	if err != nil || res.Stale {
		t.Fatalf("first tap: %+v, %v", res, err)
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
	if got := BpField(t, r.a, "$.state"); got != "dropped" {
		t.Errorf("state %q after the stale tap, want dropped and unchanged", got)
	}
}
