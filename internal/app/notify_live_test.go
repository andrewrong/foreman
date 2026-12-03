package app

import (
	"context"
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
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
	// A distinct requirement id per run, so a tap on a message left over from an
	// earlier run (same fresh-database ask id) cannot answer this run's ask.
	reqID := fmt.Sprintf("R%d", 1000+rand.IntN(9000))
	askID := openAsk(t, a, reqID, &state.AskContent{
		What: "Live test: tap any button", Changes: "nothing, this is a test", Checked: "TestTelegramLive",
		Options:     []state.AskOption{{ID: "resume", Label: "Yes, resume"}, {ID: "drop", Label: "No, terminate"}},
		Recommended: "resume"})
	st := ask.Store{DB: a.Stores.Work, Clock: clk}

	var mu sync.Mutex
	var logged []string
	offsetFile := filepath.Join(t.TempDir(), "offset")
	n, err := telegram.New(telegram.Config{Token: strings.TrimSpace(string(raw)), ChatID: chat, OffsetFile: offsetFile,
		Answerer: ask.Answerer{Store: st, Deliver: a.ownerAnswer}, Check: ownerTextChecker(t.TempDir()),
		Logf: func(f string, args ...any) { mu.Lock(); logged = append(logged, fmt.Sprintf(f, args...)); mu.Unlock() }})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute) // hang-guard
	defer cancel()
	done := make(chan struct{})
	go func() { n.Run(ctx); close(done) }()

	pump := &ask.Pump{Store: st, Out: n, Check: ownerTextChecker(t.TempDir()), Clock: clk}
	if sent, err := pump.Tick(ctx); sent != 1 || err != nil {
		t.Fatalf("send: %d, %v", sent, err)
	}
	t.Log("ask sent; tap a button in the chat (5 minutes)")

	// Wait for the ask itself to be answered: messages already waiting on the bot
	// (a "/start", a "hi") also advance the offset, so the offset is no signal.
	for {
		row, err := st.Get(context.Background(), askID)
		if err == nil && row.Status == "answered" {
			if row.Answer != "resume" && row.Answer != "drop" {
				t.Fatalf("answer %q", row.Answer)
			}
			t.Logf("answered: %s", row.Answer)
			break
		}
		select {
		case <-ctx.Done():
			t.Fatal("no tap within 5 minutes")
		case <-clock.Real().After(time.Second): // live test: the owner taps a real chat, so real time is the point
		}
	}
	cancel()
	<-done
	mu.Lock()
	defer mu.Unlock()
	for _, l := range logged {
		if strings.Contains(l, "edit message") {
			t.Errorf("message was not edited: %s", l)
		}
	}
}
