package notifywire

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/app/notifywire/chattest"
	"github.com/andrewrong/foreman/internal/notify/ask"
	"github.com/andrewrong/foreman/internal/notify/telegram"
	"github.com/andrewrong/foreman/internal/pipeline/lifecycle"
	"github.com/andrewrong/foreman/internal/pipeline/state"
	"github.com/andrewrong/privguard"
)

// The Telegram sender takes privguard.Checked only, so a raw
// string does not compile; privguard.Checked is made only by a privguard checker (D-126 3, 5).
var (
	_ ask.Sender                                                                   = (*telegram.Notifier)(nil)
	_ func(context.Context, privguard.Checked) error                               = (*telegram.Notifier)(nil).SendText
	_ func(context.Context, ask.Ask, privguard.Checked, []privguard.Checked) error = (*telegram.Notifier)(nil).SendAsk
	_ func(context.Context, privguard.Checked, string) error                       = (*telegram.Notifier)(nil).SendIntakeReply
)

// test:outbound-text-requires-checked (D-126 3, 5; D-132), Telegram side: every
// message that leaves through the real notifier, whichever path composed it
// (ask, notice, digest or alert text, intake reply), has its lines holding a
// secret replaced by the placeholder, button labels included; paths and terms
// the owner needs to see stay. The forge side, which keeps the full P2 and
// terms check, is TestForgeWritesAreCheckedText in internal/forge/ops.
func TestOutboundTextRequiresChecked(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	term := "gh" + "p_" + "R7kQ2mX9vL4tP8wZ3bN6cD1fG5hJ0sA2yU9a" // a token-shaped secret, built at run time
	userHome := "/" + "Us" + "ers/" + "someone/proj"

	db, clk := newStores(t, time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC))
	api := chattest.NewBot(t)
	check := TextChecker()
	n, err := telegram.New(telegram.Config{Token: chattest.Token, ChatID: chattest.Chat, ServerURL: api.URL(),
		Answerer: ask.Answerer{Store: ask.Store{DB: db, Clock: clk}, Deliver: bpOf(db, clk).OwnerAnswer}, Check: check})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := telegram.New(telegram.Config{Token: chattest.Token, ChatID: chattest.Chat}); err == nil {
		t.Fatal("a notifier without a checker must not be built")
	}

	openAsk(t, db, "R1", &state.AskContent{HItem: "H1", What: "first line is fine\nthe " + term + " account is short",
		Changes: "none", Checked: "see " + userHome, Recommended: "resume",
		Options: []state.AskOption{{ID: "resume", Label: "resume " + term}, {ID: "drop", Label: "terminate"}}})
	chattest.Exec(t, db, `INSERT INTO notify_queue (kind, req_id, subject, message, created_at) VALUES ('remind', 'R1', 'R1', ?, 't')`, "notice about "+term)

	pump := &ask.Pump{Store: ask.Store{DB: db, Clock: clk}, Out: n, Check: check, Clock: clk}

	// Readable again: ask and notice go out, redacted.
	if sent, err := pump.Tick(ctx); sent != 2 || err != nil {
		t.Fatalf("tick: sent %d, %v", sent, err)
	}
	run := New(n, check)
	if err := run.SendText(ctx, "digest\nholding "+term+" and "+userHome+"\nend"); err != nil {
		t.Fatal(err)
	}
	if err := (intakeReplier{tg: n, check: check}).Reply(ctx, lifecycle.IntakeReply{Text: "draft mentions " + term, RunID: "run1"}); err != nil {
		t.Fatal(err)
	}
	if err := New(n, nil).SendText(ctx, "no checker"); err == nil {
		t.Fatal("a run without a checker must send nothing")
	}

	if len(api.Sent()) != 4 {
		t.Fatalf("%d messages sent, want ask, notice, digest, intake reply", len(api.Sent()))
	}
	all := fmt.Sprint(api.Sent())
	if strings.Contains(all, term) {
		t.Errorf("the token reached the Telegram API: %s", all)
	}
	if !strings.Contains(all, "someone/proj") {
		t.Errorf("a path the owner needs to see was removed: %s", all)
	}
	askMsg, _ := api.Sent()[0]["text"].(string)
	if !strings.Contains(askMsg, "Changes: none") || strings.Count(askMsg, "[该行含敏感内容，已隐去]") == 0 {
		t.Errorf("ask message:\n%s", askMsg)
	}
	digest, _ := api.Sent()[2]["text"].(string)
	if digest != "digest\n[该行含敏感内容，已隐去]\nend" { // the token line; the path shares it
		t.Errorf("digest = %q, want only the hit line replaced", digest)
	}
	buttons := api.Sent()[0]["reply_markup"].(map[string]any)["inline_keyboard"].([]any)[0].([]any)
	if label, _ := buttons[0].(map[string]any)["text"].(string); !strings.Contains(label, "[该行含敏感内容，已隐去]") {
		t.Errorf("first button label %q must be replaced", label)
	}
}
