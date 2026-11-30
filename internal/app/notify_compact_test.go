package app

import (
	"context"
	"database/sql"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/andrewrong/foreman/internal/notify/ask"
	"github.com/andrewrong/foreman/internal/notify/telegram"
	"github.com/andrewrong/foreman/internal/pipeline/state"
)

func structuredAsk(situation string) *state.AskContent {
	return &state.AskContent{
		HItem: "H1", Category: "D", Title: "Raise the cost cap for the sync work?", Situation: situation,
		Options: []state.AskOption{
			{ID: "resume", Label: "Raise the cap", Effect: "Work continues; expect about 6 USD more spend."},
			{ID: "replan", Label: "Replan smaller", Effect: "The planner cuts the scope; one more planner run."},
			{ID: "drop", Label: "Stop here", Effect: "The requirement ends; the 9 USD spent so far is lost."},
		},
		Recommended: "replan",
		Facts:       []state.AskFact{{Text: "FACTMARK spent 9 USD", Source: "SOURCEMARK runs.cost_usd"}},
		Inferred:    []string{"INFERMARK the loop is retrying a flaky call"},
		What:        "w", Changes: "c", Checked: "k",
	}
}

// test:telegram-ask-compact (D-134 4): Telegram gets the category label, the
// title, the situation, every option with its effect and the recommended one
// marked, within 1200 characters including the buttons; facts and inferred
// are not sent; a long situation is cut with a pointer to foreman status.
func TestTelegramAskCompact(t *testing.T) {
	send := func(content *state.AskContent) (text string, row ask.Row, buttons []any, api *fakeAPI) {
		a, clk := notifyApp(t, time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC))
		api = newFakeAPI(t)
		id := openAsk(t, a, "R1", content)
		st := ask.Store{DB: a.Stores.Work, Clock: clk}
		n, err := telegram.New(telegram.Config{Token: testToken, ChatID: ownerChat, ServerURL: api.srv.URL,
			OffsetFile: t.TempDir() + "/offset", Answerer: ask.Answerer{Store: st, Deliver: a.ownerAnswer}, Check: ownerTextChecker(t.TempDir())})
		if err != nil {
			t.Fatal(err)
		}
		p := &ask.Pump{Store: st, Out: n, Check: ownerTextChecker(t.TempDir()), Clock: clk}
		if sent, err := p.Tick(context.Background()); sent != 1 || err != nil {
			t.Fatalf("tick: %d %v", sent, err)
		}
		m := api.sent[0]
		text, _ = m["text"].(string)
		buttons = m["reply_markup"].(map[string]any)["inline_keyboard"].([]any)[0].([]any)
		row, err = st.Get(context.Background(), id)
		if err != nil {
			t.Fatal(err)
		}
		return text, row, buttons, api
	}
	total := func(text string, buttons []any) int {
		n := utf8.RuneCountInString(text)
		for _, b := range buttons {
			n += utf8.RuneCountInString(b.(map[string]any)["text"].(string))
		}
		return n
	}

	// A short ask is sent whole.
	text, row, buttons, _ := send(structuredAsk("Spend reached the cap twice because the sync step retries."))
	for _, want := range []string{"[D 费用]", "Raise the cost cap for the sync work?", "Spend reached the cap twice",
		"Work continues; expect about 6 USD more spend.", "The planner cuts the scope", "The requirement ends",
		"★ 推荐 Replan smaller"} {
		if !strings.Contains(text, want) {
			t.Errorf("message lacks %q:\n%s", want, text)
		}
	}
	for _, not := range []string{"FACTMARK", "SOURCEMARK", "INFERMARK", "What:", "Checked:", "完整内容见"} {
		if strings.Contains(text, not) {
			t.Errorf("message must not contain %q:\n%s", not, text)
		}
	}
	if len(buttons) != 3 || !strings.HasPrefix(buttons[1].(map[string]any)["text"].(string), "★ ") {
		t.Errorf("buttons %v: want three, the recommended one marked", buttons)
	}
	if row.Category != "D" || len(row.Facts) != 1 || row.Facts[0].Source != "SOURCEMARK runs.cost_usd" || len(row.Inferred) != 1 {
		t.Errorf("stored ask %+v: category and facts must be kept for foreman status", row.Ask)
	}

	// A long situation is cut, the note says where the rest is, and the whole
	// message stays within the budget.
	text, row, buttons, _ = send(structuredAsk(strings.Repeat("长", 5000)))
	if n := total(text, buttons); n > 1200 {
		t.Errorf("message and buttons are %d characters, want <= 1200", n)
	}
	if !strings.Contains(text, "完整内容见 foreman status") || !strings.Contains(text, "★ 推荐 Replan smaller") ||
		!strings.Contains(text, "The requirement ends") {
		t.Errorf("truncated message must keep the note and every option:\n%s", text)
	}
	if utf8.RuneCountInString(row.Situation) != 5000 {
		t.Errorf("stored situation has %d characters: the full text must be kept", utf8.RuneCountInString(row.Situation))
	}
}

// Rows made before D-134 have no category and no content: they are sent and
// shown as before.
func TestAskWithoutCategoryShowsAsBefore(t *testing.T) {
	a, clk := notifyApp(t, time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC))
	id := openAsk(t, a, "R1", structuredAsk("a situation"))
	err := a.Stores.Work.Write(context.Background(), func(tx *sql.Tx) error {
		_, err := tx.Exec(`UPDATE asks SET category = NULL, content = NULL WHERE id = ?`, id)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	row, err := ask.Store{DB: a.Stores.Work, Clock: clk}.Get(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	if row.Category != "" || row.Title != "" {
		t.Fatalf("legacy row %+v", row.Ask)
	}
	if err := row.Ask.Validate(); err != nil {
		t.Fatal(err)
	}
	if text := row.Ask.Text(); !strings.Contains(text, "What:") || !strings.Contains(text, "Recommended:") {
		t.Errorf("legacy text %q", text)
	}
}
