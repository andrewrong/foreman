package e2e

import (
	"context"
	"database/sql"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/api/client"
	"github.com/andrewrong/foreman/internal/api/server"
	. "github.com/andrewrong/foreman/internal/app/e2e/kit"
	"github.com/andrewrong/foreman/internal/testkit"
)

// A main-window note about an open ask reaches the owner's phone with that ask's
// buttons and its whole text, and a tap answers the ask the way the ask's own
// message would. The ask is an H5 hold, which foremand never sends to Telegram
// by itself (D-110 2): the note is the only way the owner sees it (D-516).
// test:note-carries-ask-buttons (D-516)
func TestNoteCarriesAskButtons(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	a, _, step, clk, cfg := RetryWorldFull(t)
	step("handed_off", 200)
	var askID, req string
	Query(t, a, `SELECT id, req_id FROM asks WHERE status = 'open'`, &askID, &req)
	if err := a.Stores.Work.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.Exec(`UPDATE asks SET h_item = 'H5' WHERE id = ?`, askID)
		return err
	}); err != nil {
		t.Fatal(err)
	}

	tg := NewFakeTelegram(t, clk)
	tg.Configure(t, &cfg)
	cfg.TelegramMinInterval = -1
	n, _, err := a.SetupNotify(cfg)
	if err != nil || n == nil {
		t.Fatalf("notify: %v", err)
	}
	wait := n.Start(ctx)
	defer wait()
	defer cancel()
	home, err := os.MkdirTemp(testkit.ShortRoot(), "fmq")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(home)
	if err := os.MkdirAll(home+"/db", 0o700); err != nil {
		t.Fatal(err)
	}
	ln, err := server.Listen(home)
	if err != nil {
		t.Fatal(err)
	}
	served := make(chan error, 1)
	go func() { served <- server.Serve(ctx, ln, server.Source{Notes: a.NoteHooks(n, clk)}.Handler()) }()
	defer func() { cancel(); <-served }()
	sock := server.SocketPath(home)
	note := func(text, ask string) (string, error) {
		clk.Advance(2 * time.Second) // one message per second to the chat
		return client.NoteAdd(ctx, sock, "owner-main", text, ask)
	}
	lastSent := func() TelegramMsg { s := tg.Sent(); return s[len(s)-1] }

	// 1. No ask: plain text, whole.
	whole := "[需审批] 这是一条没有询问的留言。" + strings.Repeat("尾部要点 ", 40) + "\n第二行：不要被截断"
	if _, err := note(whole, ""); err != nil {
		t.Fatal(err)
	}
	if m := lastSent(); m.Text != "主窗口留言 #1（来自 owner-main）："+whole || len(m.Buttons) != 0 {
		t.Errorf("plain note: %q buttons %v", m.Text, m.Buttons)
	}

	// 2. A note that names an open ask carries its buttons and its whole text.
	body := "[需审批] 流水线 " + req + " coder 用到 125 回合超上限 100（费用约 4.74/5 美元），" + askID + "：resume 继续 / drop 放弃？\n主窗口建议 resume，因为只差最后一轮。"
	if _, err := note(body, ""); err != nil {
		t.Fatal(err)
	}
	m := lastSent()
	if want := "主窗口留言 #2（来自 owner-main）：" + body; m.Text != want {
		t.Errorf("note with ask: text %q", m.Text)
	}
	if len(m.Buttons) < 2 {
		t.Fatalf("buttons: %v", m.Buttons)
	}
	for _, b := range m.Buttons {
		if !strings.HasPrefix(b, "ask|"+askID+"|") {
			t.Errorf("button %q is not for %s", b, askID)
		}
	}

	// 3. A tap answers the ask like the ask's own message: the row is answered
	// with that option, and the note text stays above the outcome.
	pick := m.Buttons[0]
	opt := strings.Split(pick, "|")[2]
	tg.Tap(pick, m.Text)
	edit := tg.NextEdit(t)
	if !strings.HasPrefix(edit, m.Text) || !strings.Contains(edit, "已回答") {
		t.Errorf("edit after tap: %q", edit)
	}
	var status, answer string
	Query(t, a, `SELECT status, COALESCE(answer, '') FROM asks WHERE id = '`+askID+`'`, &status, &answer)
	if status != "answered" || answer != opt {
		t.Errorf("ask after tap: %s %q, want answered %q", status, answer, opt)
	}

	// 4. A second tap on the same note changes nothing.
	tg.Tap(m.Buttons[len(m.Buttons)-1], m.Text)
	if edit := tg.NextEdit(t); !strings.Contains(edit, "已处理") {
		t.Errorf("edit after second tap: %q", edit)
	}
	Query(t, a, `SELECT status, COALESCE(answer, '') FROM asks WHERE id = '`+askID+`'`, &status, &answer)
	if answer != opt {
		t.Errorf("second tap changed the answer to %q", answer)
	}

	// 5. An explicit --ask that does not exist is refused before anything is
	// saved or sent; one that is already answered gets a plain note.
	sent := len(tg.Sent())
	if _, err := note("whatever", "Q-nope-1"); err == nil {
		t.Error("unknown ask was accepted")
	}
	if len(tg.Sent()) != sent {
		t.Error("a refused note was sent")
	}
	if _, err := note("about the handled one", askID); err != nil {
		t.Fatal(err)
	}
	if m := lastSent(); len(m.Buttons) != 0 || !strings.Contains(m.Text, "about the handled one") {
		t.Errorf("note on an answered ask: %q %v", m.Text, m.Buttons)
	}
	if rej := tg.Rejected(); len(rej) != 0 {
		t.Errorf("fake telegram refused: %v", rej)
	}
}
