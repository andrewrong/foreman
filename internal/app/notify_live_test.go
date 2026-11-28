package app

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/notify/ask"
	"github.com/andrewrong/foreman/internal/notify/telegram"
	"github.com/andrewrong/foreman/internal/pipeline/state"
)

// TestTelegramLive sends one ask with two buttons (resume, drop) to the real chat and waits up to five minutes for the owner's
// tap. It checks that the answer reached the state machine and that the
// message was edited (no API error on the edit). The ask lives in a temporary
// database, so nothing outside the test changes.
//
// Gated by FOREMAN_TEST_TELEGRAM_TOKEN_FILE (a file holding the bot token) and
// FOREMAN_TEST_TELEGRAM_CHAT (the chat id).
func TestTelegramLive(t *testing.T) {
	tokFile, chatStr := os.Getenv("FOREMAN_TEST_TELEGRAM_TOKEN_FILE"), os.Getenv("FOREMAN_TEST_TELEGRAM_CHAT")
	if tokFile == "" || chatStr == "" {
		t.Skip("FOREMAN_TEST_TELEGRAM_TOKEN_FILE / FOREMAN_TEST_TELEGRAM_CHAT not set")
	}
	chat, err := strconv.ParseInt(chatStr, 10, 64)
	if err != nil {
		t.Fatalf("FOREMAN_TEST_TELEGRAM_CHAT is not a number")
	}
	raw, err := os.ReadFile(tokFile)
	if err != nil {
		t.Fatalf("read token file: %v", err)
	}
	a, clk := notifyApp(t, time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC))
	askID := openAsk(t, a, "R1", &state.AskContent{
		What: "Live test: tap any button", Changes: "nothing, this is a test", Checked: "TestTelegramLive",
		Options:     []state.AskOption{{ID: "resume", Label: "Yes, resume"}, {ID: "drop", Label: "No, terminate"}},
		Recommended: "resume"})
	st := ask.Store{DB: a.Stores.Work, Clock: clk}

	var mu sync.Mutex
	var logged []string
	offsetFile := filepath.Join(t.TempDir(), "offset")
	n, err := telegram.New(telegram.Config{Token: strings.TrimSpace(string(raw)), ChatID: chat, OffsetFile: offsetFile,
		Answerer: ask.Answerer{Store: st, Deliver: a.ownerAnswer},
		Logf:     func(f string, _ ...any) { mu.Lock(); logged = append(logged, f); mu.Unlock() }})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	done := make(chan struct{})
	go func() { n.Run(ctx); close(done) }()

	pump := &ask.Pump{Store: st, Out: n, Clock: clk}
	if sent, err := pump.Tick(ctx); sent != 1 || err != nil {
		t.Fatalf("send: %d, %v", sent, err)
	}
	t.Log("ask sent; tap a button in the chat (5 minutes)")

	// The offset is saved only after the handler (answer and edit) returned.
	for ctx.Err() == nil {
		if b, err := os.ReadFile(offsetFile); err == nil && len(b) > 0 {
			break
		}
		runtime.Gosched()
	}
	if ctx.Err() != nil {
		t.Fatal("no tap within 5 minutes")
	}
	cancel()
	<-done
	row, err := st.Get(context.Background(), askID)
	if err != nil || row.Status != "answered" || (row.Answer != "resume" && row.Answer != "drop") {
		t.Fatalf("ask row after tap: %+v %v", row, err)
	}
	mu.Lock()
	defer mu.Unlock()
	for _, l := range logged {
		if strings.Contains(l, "edit message") {
			t.Errorf("message was not edited: %s", l)
		}
	}
}
