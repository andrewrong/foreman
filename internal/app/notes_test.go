package app

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/api/client"
	"github.com/andrewrong/foreman/internal/api/server"
	"github.com/andrewrong/foreman/internal/notify/ask"
	"github.com/andrewrong/foreman/internal/notify/telegram"
)

// noteRig serves the note commands of a real App over a real socket, with the
// owner's Telegram notifier pointed at a fake Bot API.
func noteRig(t *testing.T, withNotify bool) (a *App, api *fakeAPI, socket string) {
	t.Helper()
	a, clk := notifyApp(t, time.Date(2026, 12, 11, 9, 30, 0, 0, time.UTC))
	api = newFakeAPI(t)
	var run *notifyRun
	if withNotify {
		check := ownerTextChecker("")
		n, err := telegram.New(telegram.Config{Token: testToken, ChatID: ownerChat, ServerURL: api.srv.URL,
			Answerer: ask.Answerer{Store: ask.Store{DB: a.Stores.Work, Clock: clk}, Deliver: a.ownerAnswer}, Check: check})
		if err != nil {
			t.Fatal(err)
		}
		run = &notifyRun{tg: n, check: check}
	}
	home := shortDir(t)
	if err := os.MkdirAll(filepath.Join(home, "db"), 0o700); err != nil {
		t.Fatal(err)
	}
	ln, err := server.Listen(home)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- server.Serve(ctx, ln, server.Source{Notes: a.NoteHooks(run, clk)}.Handler()) }()
	t.Cleanup(func() { cancel(); <-done })
	return a, api, server.SocketPath(home)
}

// A window's note is saved with who and when, the owner gets a one-line
// Chinese notice, main lists it, and done hides it (D-378).
// test:main-note-add-notifies-owner (D-378)
func TestMainNoteAddNotifiesOwner(t *testing.T) {
	ctx := context.Background()
	a, api, sock := noteRig(t, true)

	text := "foreman status 在 daemon 重启后卡住\n复现：先 restart 再 status。" + strings.Repeat("长", 80)
	msg, err := client.NoteAdd(ctx, sock, "optdesk", text)
	if err != nil || !strings.Contains(msg, "#1") {
		t.Fatalf("add: %q, %v", msg, err)
	}

	var from, stored, status, ts string
	if err := a.Stores.Work.Read(ctx, func(tx *sql.Tx) error {
		return tx.QueryRow(`SELECT from_window, text, status, ts FROM main_notes WHERE id = 1`).Scan(&from, &stored, &status, &ts)
	}); err != nil {
		t.Fatal(err)
	}
	if from != "optdesk" || stored != strings.TrimSpace(text) || status != "open" || !strings.HasPrefix(ts, "2026-12-11T09:30:00") {
		t.Errorf("row: %q %q %q %q", from, stored, status, ts)
	}

	await(t, api, "the notice", func(f *fakeAPI) bool { return len(f.sent) == 1 })
	api.mu.Lock()
	got, _ := api.sent[0]["text"].(string)
	api.mu.Unlock()
	if !strings.HasPrefix(got, "主窗口留言 #1（来自 optdesk）：foreman status 在 daemon 重启后卡住") || strings.Contains(got, "复现") || strings.Contains(got, "\n") {
		t.Errorf("owner notice: %q", got)
	}

	list, err := client.NoteList(ctx, sock)
	if err != nil || !strings.Contains(list, "#1") || !strings.Contains(list, "来自 optdesk") || !strings.Contains(list, "复现：先 restart 再 status。") {
		t.Fatalf("list: %q, %v", list, err)
	}
	if _, err := client.NoteDone(ctx, sock, 1); err != nil {
		t.Fatal(err)
	}
	if list, err = client.NoteList(ctx, sock); err != nil || list != "" {
		t.Errorf("list after done: %q, %v", list, err)
	}
	if _, err := client.NoteDone(ctx, sock, 1); err == nil || !strings.Contains(err.Error(), "已处理") {
		t.Errorf("done twice: %v", err)
	}
	if _, err := client.NoteDone(ctx, sock, 42); err == nil || !strings.Contains(err.Error(), "不存在") {
		t.Errorf("done unknown: %v", err)
	}
}

// With notify off the note is still saved; the answer says nobody was told.
// test:main-note-saved-without-notify (D-378)
func TestMainNoteSavedWithoutNotify(t *testing.T) {
	ctx := context.Background()
	_, _, sock := noteRig(t, false)
	msg, err := client.NoteAdd(ctx, sock, "optdesk", "keep this")
	if err != nil || !strings.Contains(msg, "#1") || !strings.Contains(msg, "未通知") {
		t.Fatalf("add: %q, %v", msg, err)
	}
	if list, _ := client.NoteList(ctx, sock); !strings.Contains(list, "keep this") {
		t.Errorf("list: %q", list)
	}
	if _, err := client.NoteAdd(ctx, sock, "optdesk", "   "); err == nil {
		t.Error("an empty note was accepted")
	}
}
