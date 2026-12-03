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

// test:inbox-reject-notifies-owner-once (D-209): a draft the owner dropped into
// the inbox is rejected; the daemon's notification wiring then tells the owner,
// in Chinese, which file, which requirement and why, through the usual outbox.
// The message is sent once: later ticks and a restart of the daemon send
// nothing more for the same file.
func TestInboxRejectNotifiesOwnerOnce(t *testing.T) {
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
	// The notice was queued by that tick; the pump takes it at its next
	// interval, which untilSent does not reach.
	wctx, wcancel := context.WithTimeout(context.Background(), tgWait) // hang-guard
	defer wcancel()
	for rejectNotices(tg) < 1 {
		select {
		case <-wctx.Done():
			t.Fatalf("no notice for the rejected draft: %s", brief(tg.Sent()))
		default:
		}
		w.Clk.AdvanceToNext(tgPump)
		runtime.Gosched()
	}
	if _, err := os.Stat(filepath.Join(inbox, "rejected", "optdesk-62.json.err.txt")); err != nil {
		t.Fatalf("the draft was not rejected: %v", err)
	}
	msg := firstRejectNotice(tg)
	for _, want := range []string{"optdesk-62.json", "R-p-62", "被拒绝"} {
		if !strings.Contains(msg, want) {
			t.Errorf("notice lacks %q: %q", want, msg)
		}
	}
	if !strings.Contains(msg, "spec") && !strings.Contains(msg, "title") {
		t.Errorf("notice does not carry the first lines of the error file: %q", msg)
	}

	// More ticks: nothing more is sent.
	idle := func(sv *serving) {
		for i := 0; i < 4; i++ {
			sv.step(time.Hour)
			for j := 0; j < 100; j++ {
				w.Clk.AdvanceToNext(tgPump)
				runtime.Gosched()
			}
		}
	}
	idle(sv)
	sv.stop()
	if c := rejectNotices(tg); c != 1 {
		t.Fatalf("%d notices after more ticks, want 1", c)
	}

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
	if c := rejectNotices(tg); c != 1 {
		t.Errorf("%d notices after a restart, want 1", c)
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

func firstRejectNotice(tg *FakeTelegram) string {
	for _, m := range tg.Sent() {
		if strings.Contains(m.Text, "optdesk-62.json") {
			return m.Text
		}
	}
	return ""
}
