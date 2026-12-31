package notifywire

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/app/notifywire/chattest"
	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/notify/ask"
	"github.com/andrewrong/foreman/internal/notify/telegram"
	"github.com/andrewrong/foreman/internal/pipeline/bpapply"
	"github.com/andrewrong/foreman/internal/store/sqlite"
	"github.com/andrewrong/privguard"
)

type rig struct {
	t      *testing.T
	api    *chattest.Bot
	db     *sqlite.DB
	clk    *clock.Fake
	st     ask.Store
	offset string
	askID  string
	bp     *bpapply.Blueprint
}

func newRig(t *testing.T) *rig {
	t.Helper()
	db, clk := newStores(t, time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC))
	askID, bp := chattest.BPAsk(t, db, clk, "R1")
	return &rig{t: t, api: chattest.NewBot(t), db: db, clk: clk, st: ask.Store{DB: db, Clock: clk},
		offset: filepath.Join(t.TempDir(), "offset"), askID: askID, bp: bp}
}

// notifier builds a Notifier whose answers go through the real state machine.
func (r *rig) notifier() *telegram.Notifier {
	n, err := telegram.New(telegram.Config{Token: chattest.Token, ChatID: chattest.Chat, ServerURL: r.api.URL(), OffsetFile: r.offset, Backoff: time.Millisecond,
		Answerer: ask.Answerer{Store: r.st, Deliver: r.bp.OwnerAnswer}, Check: TextChecker()})
	if err != nil {
		r.t.Fatal(err)
	}
	return n
}

// run starts polling and returns a stop function that waits for Run to end.
func (r *rig) run(n *telegram.Notifier) (stop func()) {
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { n.Run(ctx); close(done) }()
	return func() {
		cancel()
		tctx, tcancel := context.WithTimeout(context.Background(), chattest.Wait) // hang-guard
		defer tcancel()
		select {
		case <-done:
		case <-tctx.Done():
			r.t.Error("Run did not stop")
		}
	}
}

// answeredWith is the answer stored on the rig's ask ("" while open).
func (r *rig) answeredWith() string {
	row, err := r.st.Get(context.Background(), r.askID)
	if err != nil {
		r.t.Fatal(err)
	}
	return row.Answer
}

func TestTelegramAskMessage(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	n := r.notifier()
	p := &ask.Pump{Store: r.st, Out: n, Check: TextChecker(), Clock: r.clk}
	if sent, err := p.Tick(context.Background()); sent != 1 || err != nil {
		t.Fatalf("tick: %d %v", sent, err)
	}
	if len(r.api.Sent()) != 1 {
		t.Fatalf("%d messages", len(r.api.Sent()))
	}
	m := r.api.Sent()[0]
	text, _ := m["text"].(string)
	for _, want := range []string{r.askID, "What:", "Changes:", "Checked:", "Recommended:"} {
		if !strings.Contains(text, want) {
			t.Errorf("message lacks %q: %s", want, text)
		}
	}
	if int64(m["chat_id"].(float64)) != chattest.Chat {
		t.Errorf("chat_id = %v", m["chat_id"])
	}
	buttons := m["reply_markup"].(map[string]any)["inline_keyboard"].([]any)[0].([]any)
	if len(buttons) != 2 { // raise, drop (the cost ask)
		t.Fatalf("%d buttons", len(buttons))
	}
	first := buttons[0].(map[string]any)
	if first["callback_data"] != "ask|"+r.askID+"|raise" || !strings.Contains(first["text"].(string), "提高上限") {
		t.Errorf("first button %v", first)
	}
	if sent, _ := p.Tick(context.Background()); sent != 0 {
		t.Errorf("ask re-sent on the next tick")
	}
}

func TestTelegramTapAnswersAndClosesMessage(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	stop := r.run(r.notifier())
	defer stop()
	r.api.Tap(10, chattest.Chat, "ask|"+r.askID+"|drop")
	r.api.Await(t, "edit", func() bool { return len(r.api.Edits()) == 1 })

	if got := r.answeredWith(); got != "drop" {
		t.Fatalf("answer in state = %q", got)
	}
	if got := chattest.BPState(t, r.db, "R1"); got != "dropped" {
		t.Errorf("requirement state = %q: the tap did not reach the blueprint", got)
	}
	e := r.api.Edits()[0]
	if !strings.Contains(e["text"].(string), "已回答：放弃该需求") {
		t.Errorf("edited text %q", e["text"])
	}
	if kb := e["reply_markup"].(map[string]any)["inline_keyboard"].([]any); len(kb) != 0 {
		t.Errorf("buttons still present: %v", kb)
	}
	if len(r.api.Answered()) != 1 {
		t.Errorf("callback not acknowledged")
	}
}

func TestTelegramForeignChatIgnored(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	stop := r.run(r.notifier())
	defer stop()
	r.api.Tap(10, chattest.Chat+1, "ask|"+r.askID+"|drop") // another chat
	r.api.Tap(11, chattest.Chat, "ask|"+r.askID+"|raise")
	r.api.Await(t, "second tap handled", func() bool { return len(r.api.Edits()) == 1 })
	if got := r.answeredWith(); got != "raise" {
		t.Fatalf("answer = %q: the foreign tap must not count", got)
	}
	if len(r.api.Answered()) != 1 {
		t.Errorf("foreign tap was answered through the API")
	}
}

func TestTelegramDoubleTap(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	stop := r.run(r.notifier())
	defer stop()
	r.api.Tap(10, chattest.Chat, "ask|"+r.askID+"|drop")
	r.api.Tap(11, chattest.Chat, "ask|"+r.askID+"|raise")
	r.api.Await(t, "both taps handled", func() bool { return len(r.api.Edits()) == 2 })
	if got := r.answeredWith(); got != "drop" {
		t.Fatalf("answer = %q: the second tap must not change it", got)
	}
	if !strings.Contains(r.api.Edits()[1]["text"].(string), "已处理") {
		t.Errorf("second edit %q", r.api.Edits()[1]["text"])
	}
}

func TestTelegramOffsetPersistedAcrossRestart(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	stop := r.run(r.notifier())
	r.api.Tap(41, chattest.Chat, "ask|"+r.askID+"|drop")
	r.api.Await(t, "tap handled", func() bool { return len(r.api.Edits()) == 1 })
	stop()
	raw, err := os.ReadFile(r.offset)
	if err != nil || strings.TrimSpace(string(raw)) != "41" {
		t.Fatalf("offset file %q, %v", raw, err)
	}

	before := len(r.api.Polls())
	stop = r.run(r.notifier()) // restart: a new process reads the file
	defer stop()
	r.api.Await(t, "poll after restart", func() bool { return len(r.api.Polls()) > before })
	first := r.api.Polls()[before]
	edits := len(r.api.Edits())
	if first != 42 {
		t.Errorf("first poll after restart used offset %d, want 42", first)
	}
	if edits != 1 {
		t.Errorf("tap handled again after restart")
	}
}

func TestTelegramErrorsDoNotLeakToken(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	n := r.notifier()
	r.api.Close()
	x, _, err := privguard.CheckText(TextChecker(), "x")
	if err != nil {
		t.Fatal(err)
	}
	err = n.SendText(context.Background(), x)
	if err == nil || strings.Contains(err.Error(), chattest.Token) {
		t.Fatalf("error %v must exist and not contain the token", err)
	}
}
