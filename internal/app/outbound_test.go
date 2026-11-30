package app

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/notify/ask"
	"github.com/andrewrong/foreman/internal/notify/telegram"
	"github.com/andrewrong/foreman/internal/pipeline/lifecycle"
	"github.com/andrewrong/foreman/internal/pipeline/state"
)

// The Telegram sender takes ask.Checked and ask.CheckedAsk only, so a raw
// string does not compile; ask.Checked is made by ask.Check from the checker
// the composition root fills with privguard (D-126 3, 5).
var (
	_ ask.Sender                                         = (*telegram.Notifier)(nil)
	_ func(context.Context, ask.Checked) error           = (*telegram.Notifier)(nil).SendText
	_ func(context.Context, ask.CheckedAsk) error        = (*telegram.Notifier)(nil).SendAsk
	_ func(context.Context, ask.Checked, string) error   = (*telegram.Notifier)(nil).SendIntakeReply
	_ func(ask.Checker, string) (ask.Checked, error)     = ask.Check
	_ func(ask.Ask, ask.Checker) (ask.CheckedAsk, error) = ask.Ask.Check
)

// test:outbound-text-requires-checked (D-126 3, 5), Telegram side: every
// message that leaves through the real notifier, whichever path composed it
// (ask, notice, digest or alert text, intake reply), has its hit lines
// replaced by the placeholder, button labels included; and when the terms list
// cannot be read nothing is sent and the ask stays unsent. The forge side is
// TestForgeWritesAreCheckedText in internal/forge/ops.
func TestOutboundTextRequiresChecked(t *testing.T) {
	ctx := context.Background()
	term := "zq" + "alias"
	home := t.TempDir()
	termsPath := TermsPath(home)
	if err := os.MkdirAll(filepath.Dir(termsPath), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(termsPath, []byte("# owner terms\n"+term+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	userHome := "/" + "Us" + "ers/" + "someone/proj"

	a, clk := notifyApp(t, time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC))
	api := newFakeAPI(t)
	check := ownerTextChecker(home)
	n, err := telegram.New(telegram.Config{Token: testToken, ChatID: ownerChat, ServerURL: api.srv.URL,
		Answerer: ask.Answerer{Store: ask.Store{DB: a.Stores.Work, Clock: clk}, Deliver: a.ownerAnswer}, Check: check})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := telegram.New(telegram.Config{Token: testToken, ChatID: ownerChat}); err == nil {
		t.Fatal("a notifier without a checker must not be built")
	}

	openAsk(t, a, "R1", &state.AskContent{HItem: "H1", What: "first line is fine\nthe " + term + " account is short",
		Changes: "none", Checked: "see " + userHome, Recommended: "resume",
		Options: []state.AskOption{{ID: "resume", Label: "resume " + term}, {ID: "drop", Label: "terminate"}}})
	err = a.Stores.Work.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.Exec(`INSERT INTO notify_queue (kind, req_id, subject, message, created_at) VALUES ('notify', 'R1', 'R1', ?, 't')`,
			"notice about "+term)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}

	// The terms list is unreadable: nothing is sent, the ask stays unsent.
	if err := os.Rename(termsPath, termsPath+".off"); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(termsPath, 0o700); err != nil {
		t.Fatal(err)
	}
	pump := &ask.Pump{Store: ask.Store{DB: a.Stores.Work, Clock: clk}, Out: n, Check: check, Clock: clk}
	if sent, err := pump.Tick(ctx); sent != 0 || err == nil {
		t.Fatalf("with an unreadable list: sent %d, err %v; want nothing sent and an error", sent, err)
	}
	if err := os.Remove(termsPath); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(termsPath+".off", termsPath); err != nil {
		t.Fatal(err)
	}
	if got := api.count(func(f *fakeAPI) int { return len(f.sent) }); got != 0 {
		t.Fatalf("%d messages left although the terms list was unreadable", got)
	}

	// Readable again: ask and notice go out, redacted.
	if sent, err := pump.Tick(ctx); sent != 2 || err != nil {
		t.Fatalf("tick: sent %d, %v", sent, err)
	}
	run := &notifyRun{tg: n, check: check}
	if err := run.sendText(ctx, "digest\nholding "+term+" and "+userHome+"\nend"); err != nil {
		t.Fatal(err)
	}
	if err := (intakeReplier{tg: n, check: check}).Reply(ctx, lifecycle.IntakeReply{Text: "draft mentions " + term, RunID: "run1"}); err != nil {
		t.Fatal(err)
	}
	if err := (&notifyRun{tg: n}).sendText(ctx, "no checker"); err == nil {
		t.Fatal("a run without a checker must send nothing")
	}

	api.mu.Lock()
	defer api.mu.Unlock()
	if len(api.sent) != 4 {
		t.Fatalf("%d messages sent, want ask, notice, digest, intake reply", len(api.sent))
	}
	all := fmt.Sprint(api.sent)
	for _, secret := range []string{term, "someone", "Users"} {
		if strings.Contains(all, secret) {
			t.Errorf("%q reached the Telegram API: %s", secret, all)
		}
	}
	askMsg, _ := api.sent[0]["text"].(string)
	if !strings.Contains(askMsg, "Changes: none") || strings.Count(askMsg, "[该行含敏感内容，已隐去]") == 0 {
		t.Errorf("ask message:\n%s", askMsg)
	}
	digest, _ := api.sent[2]["text"].(string)
	if digest != "digest\n[该行含敏感内容，已隐去]\nend" {
		t.Errorf("digest = %q, want only the hit line replaced", digest)
	}
	buttons := api.sent[0]["reply_markup"].(map[string]any)["inline_keyboard"].([]any)[0].([]any)
	if label, _ := buttons[0].(map[string]any)["text"].(string); !strings.Contains(label, "[该行含敏感内容，已隐去]") {
		t.Errorf("first button label %q must be replaced", label)
	}
}
