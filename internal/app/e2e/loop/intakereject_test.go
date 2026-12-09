package loop

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/app"
	. "github.com/andrewrong/foreman/internal/app/e2e/kit"
	"github.com/andrewrong/foreman/internal/pipeline/lifecycle"
)

// test:inbox-reject-is-recorded-once (D-290, queue rules of D-209): a draft the
// owner dropped into the inbox is rejected and the notice is recorded once, in
// Chinese, in notify_queue (which file, which requirement, why) for foreman
// status. That long notice is not pushed to Telegram: not by the first ticks,
// not after a restart of the daemon, and the restart does not record it a
// second time; the one-line outcome of D-360 is pushed once.
func TestInboxRejectIsRecordedOnce(t *testing.T) {
	t.Parallel()
	var tg *FakeTelegram
	w := newCIWorldTuned(t, noSeed, func(cfg *app.Config) {
		tg = NewFakeTelegram(t, cfg.Clock)
		tg.Configure(t, cfg)
	})
	inbox := lifecycle.InboxDir(w.Cfg.Home)
	if err := os.MkdirAll(inbox, 0o700); err != nil {
		t.Fatal(err)
	}
	// A draft that names its requirement but lacks everything else.
	draft := `{"schema_version": 1, "req_id": "R-p-62", "size": "s", "ready": true}`
	if err := os.WriteFile(filepath.Join(inbox, "optdesk-62.json"), []byte(draft), 0o600); err != nil {
		t.Fatal(err)
	}

	n, _, err := w.App.SetupNotify(w.Cfg)
	if err != nil || n == nil {
		t.Fatalf("notification is off: %v", err)
	}
	w.App.AttachCIKit(n)
	ctx, cancel := context.WithCancel(context.Background())
	wait := n.Start(ctx)
	defer func() { cancel(); wait() }()
	sv := serve(t, w.App, w.Cfg, w.Clk, time.Hour, nil)
	got := false
	untilSent(t, w, func() bool {
		select {
		case <-sv.ticks:
			got = true
		default:
		}
		return got
	})
	if _, err := os.Stat(filepath.Join(inbox, "rejected", "optdesk-62.json.err.txt")); err != nil {
		t.Fatalf("the draft was not rejected: %v", err)
	}
	var msg string
	Query(t, w.App, `SELECT message FROM notify_queue WHERE kind = 'intake_rejected' AND subject = 'optdesk-62.json' AND sent_at IS NULL`, &msg)
	for _, want := range []string{"optdesk-62.json", "R-p-62", "被拒绝"} {
		if !strings.Contains(msg, want) {
			t.Errorf("recorded notice lacks %q: %q", want, msg)
		}
	}

	idle := func(sv *serving) {
		for i := 0; i < 4; i++ {
			sv.step(time.Hour)
			for j := 0; j < 100; j++ { // let the pump's ticks run
				w.Clk.AdvanceToNext(tgPump)
				runtime.Gosched()
			}
		}
	}
	idle(sv)
	sv.stop()

	// A restart: the file is in rejected/ and the queue row remembers it.
	cancel()
	wait()
	w.restart()
	n2, _, err := w.App.SetupNotify(w.Cfg)
	if err != nil || n2 == nil {
		t.Fatalf("notification is off after restart: %v", err)
	}
	ctx2, cancel2 := context.WithCancel(context.Background())
	wait2 := n2.Start(ctx2)
	defer func() { cancel2(); wait2() }()
	sv2 := serve(t, w.App, w.Cfg, w.Clk, time.Hour, nil)
	<-sv2.ticks
	idle(sv2)
	sv2.stop()

	if c := rejectNotices(tg); c != 0 {
		t.Errorf("%d long rejection notices reached Telegram, want none: %s", c, brief(tg.Sent()))
	}
	// D-360: the owner gets the one-line outcome, once, restart included.
	lines := 0
	for _, m := range tg.Sent() {
		if strings.HasPrefix(m.Text, "R-p-62 ") && strings.Contains(m.Text, " intake 已拒绝：") {
			lines++
		}
	}
	if lines != 1 {
		t.Errorf("%d outcome lines reached Telegram, want 1: %s", lines, brief(tg.Sent()))
	}
	var rows int
	Query(t, w.App, `SELECT COUNT(*) FROM notify_queue WHERE kind = 'intake_rejected' AND subject = 'optdesk-62.json'`, &rows)
	if rows != 1 {
		t.Errorf("%d recorded rejection notices, want 1", rows)
	}
	if got := tg.Rejected(); len(got) != 0 {
		t.Errorf("the daemon broke Telegram's rules: %v", got)
	}
}

func rejectNotices(tg *FakeTelegram) int {
	n := 0
	for _, m := range tg.Sent() {
		if strings.Contains(m.Text, "optdesk-62.json") {
			n++
		}
	}
	return n
}
