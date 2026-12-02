package app

// The wiring of the Telegram sender boundary (D-199) above the Notifier: the
// real Pump and the real notifyRun.sendText against the fake Bot API, which
// refuses text over 4096 units and can inject failures. The limits themselves
// are tested in internal/notify/telegram.

import (
	"context"
	"database/sql"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/notify/ask"
	"github.com/andrewrong/foreman/internal/notify/telegram"
	"github.com/andrewrong/foreman/internal/pipeline/state"
)

// blockedBot builds a Notifier on the fake API that retries without waiting.
func blockedBot(t *testing.T, api *fakeAPI) *telegram.Notifier {
	t.Helper()
	tg, err := telegram.New(telegram.Config{Token: testToken, ChatID: ownerChat, ServerURL: api.srv.URL,
		Check: ownerTextChecker(""), MinInterval: -1, Backoff: time.Nanosecond})
	if err != nil {
		t.Fatal(err)
	}
	return tg
}

// queueNotice puts a message on the notify queue the way the pipeline does.
func queueNotice(t *testing.T, a *App, req, msg string) {
	t.Helper()
	if err := state.InsertRequirement(context.Background(), a.Stores.Work, submittedReq(req)); err != nil {
		t.Fatal(err)
	}
	err := a.Stores.Work.Write(context.Background(), func(tx *sql.Tx) error {
		_, err := tx.Exec(`INSERT INTO notify_queue (kind, req_id, subject, message, created_at) VALUES ('notify', ?, ?, ?, 't')`, req, req, msg)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
}

// A long notice and a blocked bot, from the pump down to the wire: the long
// notice arrives in order and whole; the blocked one is tried once, not on
// every tick.
func TestTelegramPumpNoticeBoundary(t *testing.T) {
	api := newFakeAPI(t)
	a, clk := notifyApp(t, time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC))
	p := &ask.Pump{Store: ask.Store{DB: a.Stores.Work, Clock: clk}, Out: blockedBot(t, api), Check: ownerTextChecker(""), Clock: clk}

	queueNotice(t, a, "R1", strings.Repeat("CI 缺口 ", 1500)) // well over 4096 units
	if n, err := p.Tick(context.Background()); n != 1 || err != nil {
		t.Fatalf("tick: %d %v", n, err)
	}
	if got := len(api.sent); got < 2 || api.reqs != got {
		t.Fatalf("a long notice must arrive as several accepted messages: %d sent of %d requests", got, api.reqs)
	}

	api.faults = []fault{{http.StatusForbidden, "Forbidden: bot was blocked by the user"}}
	queueNotice(t, a, "R2", "second")
	before := api.reqs
	for i := 0; i < 4; i++ {
		if n, err := p.Tick(context.Background()); n != 0 || err != nil {
			t.Fatalf("tick %d after a permanent failure: %d %v", i, n, err)
		}
	}
	if api.reqs != before+1 {
		t.Errorf("a permanently failing notice was sent %d times, want once", api.reqs-before)
	}
}

// The path of the CI-kit reminder, the daily brief and the rescue notices is
// notifyRun.sendText: an oversize text arrives in parts, a blocked bot reads as
// delivered so those callers stop re-sending every tick, a transient failure is
// still reported.
func TestTelegramSendTextCallersDoNotLoop(t *testing.T) {
	api := newFakeAPI(t)
	n := &notifyRun{tg: blockedBot(t, api), check: ownerTextChecker("")}
	ctx := context.Background()
	if err := n.sendText(ctx, strings.Repeat("CI 提醒：缺口 workflows/ci.yml:test\n", 300)); err != nil || len(api.sent) < 2 || api.reqs != len(api.sent) {
		t.Fatalf("long text: err %v, %d sent of %d requests", err, len(api.sent), api.reqs)
	}
	api.faults = []fault{{http.StatusForbidden, "Forbidden: bot was blocked by the user"}}
	if err := n.sendText(ctx, "again"); err != nil {
		t.Fatalf("a permanent failure must read as delivered, got %v", err)
	}
	bad := fault{http.StatusBadGateway, "Bad Gateway"}
	api.faults = []fault{bad, bad, bad, bad}
	if err := n.sendText(ctx, "again"); err == nil {
		t.Fatal("a transient failure must still be reported so the caller retries later")
	}
}
