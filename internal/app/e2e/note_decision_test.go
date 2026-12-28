package e2e

import (
	"context"
	"errors"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/api/client"
	"github.com/andrewrong/foreman/internal/api/server"
	"github.com/andrewrong/foreman/internal/app"
	. "github.com/andrewrong/foreman/internal/app/e2e/kit"
	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/testkit"
)

// fakeMain stands in for the main window: it records what foremand leaves in its
// mailbox and whether it was woken, and is running or not as the test says.
type fakeMain struct {
	mu      sync.Mutex
	up      bool
	mailbox []string
	wakes   int
}

func (f *fakeMain) set(up bool) { f.mu.Lock(); f.up = up; f.mu.Unlock() }

func (f *fakeMain) window() *app.MainWindow {
	return &app.MainWindow{
		Running: func(id string) (bool, error) { f.mu.Lock(); defer f.mu.Unlock(); return id == "main" && f.up, nil },
		Note: func(id, text string) error {
			f.mu.Lock()
			defer f.mu.Unlock()
			if id != "main" {
				return errors.New("not main")
			}
			f.mailbox = append(f.mailbox, text)
			return nil
		},
		Wake: func(id string) error { f.mu.Lock(); f.wakes++; f.mu.Unlock(); return nil },
	}
}

func (f *fakeMain) seen() ([]string, int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.mailbox...), f.wakes
}

// decisionRig is a foremand notifier with a fake Telegram, a fake main window
// and a real socket serving the note hooks.
type decisionRig struct {
	t    *testing.T
	ctx  context.Context
	a    *app.App
	tg   *FakeTelegram
	clk  *clock.Fake
	win  *fakeMain
	sock string
}

func newDecisionRig(t *testing.T) *decisionRig {
	ctx, cancel := context.WithCancel(context.Background())
	a, _, _, clk, cfg := RetryWorldFull(t)
	r := &decisionRig{t: t, ctx: ctx, a: a, clk: clk, win: &fakeMain{}, tg: NewFakeTelegram(t, clk)}
	r.tg.Configure(t, &cfg)
	cfg.TelegramMinInterval = -1
	cfg.MainWindow = r.win.window()
	n, _, err := a.SetupNotify(cfg)
	if err != nil || n == nil {
		t.Fatalf("notify: %v", err)
	}
	wait := n.Start(ctx)
	home, err := os.MkdirTemp(testkit.ShortRoot(), "fmd")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(home+"/db", 0o700); err != nil {
		t.Fatal(err)
	}
	ln, err := server.Listen(home)
	if err != nil {
		t.Fatal(err)
	}
	served := make(chan error, 1)
	go func() { served <- server.Serve(ctx, ln, server.Source{Notes: a.NoteHooks(n, clk)}.Handler()) }()
	t.Cleanup(func() { cancel(); <-served; wait(); os.RemoveAll(home) })
	r.sock = server.SocketPath(home)
	return r
}

func (r *decisionRig) decide(q string, opts []server.NoteOption) TelegramMsg {
	r.t.Helper()
	r.clk.Advance(2 * time.Second) // one message per second to the chat
	if _, err := client.NoteAsk(r.ctx, r.sock, "owner-main", q, opts); err != nil {
		r.t.Fatal(err)
	}
	s := r.tg.Sent()
	return s[len(s)-1]
}

func (r *decisionRig) list() string {
	r.t.Helper()
	out, err := client.NoteList(r.ctx, r.sock)
	if err != nil {
		r.t.Fatal(err)
	}
	return out
}

func (r *decisionRig) mailbox() []string { box, _ := r.win.seen(); return box }

// The main window files a decision with `foreman note --decide`: the owner's
// phone gets the question with one tap button per option, the tap is recorded,
// and the answer reaches the main window, which never has to read the chat. A
// running main window gets the answer pushed and the note is done; a closed one
// finds the answer on its note list (D-528).
// test:note-decision-answer-reaches-main (D-528)
func TestNoteDecisionAnswerReachesMain(t *testing.T) {
	t.Parallel()
	r := newDecisionRig(t)
	var asksBefore int
	Query(t, r.a, `SELECT COUNT(*) FROM asks`, &asksBefore)
	m := r.checkOwnerMessage()
	r.checkRunningMainAnswered(m)
	r.checkClosedMainKeepsAnswer()
	var asksAfter int
	Query(t, r.a, `SELECT COUNT(*) FROM asks`, &asksAfter)
	if asksAfter != asksBefore {
		t.Errorf("asks %d -> %d: a decision note must not open a requirement ask", asksBefore, asksAfter)
	}
	r.checkRefusals()
	if rej := r.tg.Rejected(); len(rej) != 0 {
		t.Errorf("fake telegram refused: %v", rej)
	}
}

// The owner gets the question with the default buttons, whole.
func (r *decisionRig) checkOwnerMessage() TelegramMsg {
	t := r.t
	q := "合并 R-x-1 的 PR 吗？\n它改了 webhook 签名校验，CI 全绿。主窗口建议批准。"
	m := r.decide(q, []server.NoteOption{{ID: "approve", Label: "批准"}, {ID: "deny", Label: "不批准"}})
	if !strings.HasPrefix(m.Text, "主窗口决策请求 #1（来自 owner-main）：") || !strings.Contains(m.Text, q) {
		t.Errorf("owner message: %q", m.Text)
	}
	if want := []string{"ask|N-1|approve|n", "ask|N-1|deny|n"}; len(m.Buttons) != 2 || m.Buttons[0] != want[0] || m.Buttons[1] != want[1] {
		t.Fatalf("buttons %v, want %v", m.Buttons, want)
	}
	if got := r.list(); !strings.Contains(got, "#1") || !strings.Contains(got, "等待 owner 回答") {
		t.Errorf("note list while waiting: %q", got)
	}
	return m
}

// Main is running: the tap is recorded, the answer lands in its mailbox, it is
// woken, and the note is done by itself. A second tap changes nothing.
func (r *decisionRig) checkRunningMainAnswered(m TelegramMsg) {
	t := r.t
	r.win.set(true)
	r.tg.Tap(m.Buttons[0], m.Text)
	if edit := r.tg.NextEdit(t); !strings.HasPrefix(edit, m.Text) || !strings.Contains(edit, "已回答：批准") {
		t.Errorf("edit after tap: %q", edit)
	}
	box, wakes := r.win.seen()
	if len(box) != 1 || !strings.Contains(box[0], "note #1 answered: approve") || !strings.Contains(box[0], "合并 R-x-1 的 PR 吗？") || wakes != 1 {
		t.Errorf("main got %q, %d wakes", box, wakes)
	}
	if got := r.list(); got != "" {
		t.Errorf("note list after delivery: %q, want it done", got)
	}
	r.tg.Tap(m.Buttons[1], m.Text)
	if edit := r.tg.NextEdit(t); !strings.Contains(edit, "已处理") {
		t.Errorf("edit after second tap: %q", edit)
	}
	if box := r.mailbox(); len(box) != 1 {
		t.Errorf("a stale tap reached main: %q", box)
	}
}

// Main is closed: nothing is pushed; the answer waits on the note list.
func (r *decisionRig) checkClosedMainKeepsAnswer() {
	t := r.t
	r.win.set(false)
	m2 := r.decide("现在部署吗？", []server.NoteOption{{ID: "go", Label: "部署"}, {ID: "wait", Label: "再等等"}})
	if m2.Buttons[0] != "ask|N-2|go|n" || m2.Buttons[1] != "ask|N-2|wait|n" {
		t.Fatalf("buttons %v", m2.Buttons)
	}
	r.tg.Tap(m2.Buttons[1], m2.Text)
	r.tg.NextEdit(t)
	if box := r.mailbox(); len(box) != 1 {
		t.Errorf("a closed main window was pushed to: %q", box)
	}
	if got := r.list(); !strings.Contains(got, "#2") || !strings.Contains(got, "owner 已回答：wait（再等等）") {
		t.Errorf("note list after answer: %q", got)
	}
	if _, err := client.NoteDone(r.ctx, r.sock, 2); err != nil {
		t.Fatal(err)
	}
	if got := r.list(); got != "" {
		t.Errorf("note list after note done: %q", got)
	}
}

// A refused decision is neither saved nor sent.
func (r *decisionRig) checkRefusals() {
	t := r.t
	sent := len(r.tg.Sent())
	if _, err := client.NoteAsk(r.ctx, r.sock, "owner-main", "one button only", []server.NoteOption{{ID: "a", Label: "A"}}); err == nil {
		t.Error("a single option was accepted")
	}
	if len(r.tg.Sent()) != sent || r.list() != "" {
		t.Error("a refused decision was saved or sent")
	}
	if _, err := r.a.NoteHooks(nil, r.clk).Ask(r.ctx, "owner-main", "nobody to ask", nil); err == nil {
		t.Error("a decision was accepted with notify off")
	}
	if r.list() != "" {
		t.Error("a decision with notify off was saved")
	}
}
