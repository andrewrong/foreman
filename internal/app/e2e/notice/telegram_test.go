package notice

import (
	"context"
	"database/sql"
	"fmt"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/app"
	. "github.com/andrewrong/foreman/internal/app/e2e/kit"
	"github.com/andrewrong/foreman/internal/pipeline/state"
	"github.com/andrewrong/foreman/internal/spec/model"
)

// tgWait is the hang-guard of one wait for the daemon goroutines; it never elapses in a passing run.
const tgWait = 30 * time.Second

// tgReach is how far ahead of now a pending wait of the daemon may be for the
// test to end it (pacing, back-off, retry_after); the pump (10 s) stays out of reach
// while the sends are driven, so the loop's 2 minute limits (D-202) are not used up;
// hour-long loop tick and the heartbeat stay out of reach too.
const tgReach = 5 * time.Second

// tgPump also reaches the pump's interval, to show that later ticks send nothing again.
const tgPump = 30 * time.Second

// tgBudget is how much virtual time one wait may use. The GitHub reading goes
// stale after ten minutes; a wait that ran the clock past that would fail the
// CI kit's read of the next tick for a reason that is the test's, not the daemon's.
const tgBudget = 5 * time.Minute

// longLines is n lines of 99 characters, each ended by a newline.
func longLines(n int) string { return strings.Repeat(strings.Repeat("y", 99)+"\n", n) }

// untilSent moves the daemon's clock from one pending wait to the next (pacing,
// back-off and retry_after waits all end on it), within tgBudget, until cond holds.
func untilSent(t *testing.T, w *CIWorld, cond func() bool) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), tgWait) // hang-guard
	defer cancel()
	start := w.Clk.Now()
	for !cond() {
		select {
		case <-ctx.Done():
			t.Fatal("the daemon did not send what the test waits for")
		default:
			if w.Clk.Now().Sub(start) < tgBudget {
				w.Clk.AdvanceToNext(tgReach)
			}
			runtime.Gosched()
		}
	}
}

func seedQueue(t *testing.T, w *CIWorld, q string, args ...any) {
	t.Helper()
	err := w.App.Stores.Work.Write(context.Background(), func(tx *sql.Tx) error {
		_, err := tx.Exec(q, args...)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
}

// test:telegram-daemon-boundary (D-199): the daemon with its real notification
// wiring talks to a Bot API that enforces Telegram's limits. A CI reminder for a
// project with very many gaps, a long hold notice, a long ask with buttons and
// a message Telegram refuses for good: the first is one short message, the
// long ones arrive split in order (buttons on the last part of the ask), a 429
// is waited out, the refused message is tried once and never again, and the
// fake records no violation.
func TestTelegramDaemonBoundary(t *testing.T) {
	t.Parallel()
	var tg *FakeTelegram
	w := NewCIWorldTuned(t, NoSeed, func(cfg *app.Config) {
		tg = NewFakeTelegram(t, cfg.Clock)
		tg.Configure(t, cfg)
	})
	var wf strings.Builder
	wf.WriteString("name: CI\non:\n  pull_request:\njobs:\n")
	for i := 0; i < 120; i++ {
		fmt.Fprintf(&wf, "  job%03d:\n    runs-on: ubuntu-latest\n    steps:\n      - run: make target%03d\n", i, i)
	}
	w.Gh.Set(func() { w.Gh.Workflows = map[string]string{"ci.yml": wf.String()} })

	req := model.Requirement{ID: "R1", Kind: model.KindFeature, Source: model.SourceOwner, Priority: model.P2,
		SpecVersion: 1, Branch: "b", Size: model.SizeS}
	if err := state.InsertRequirement(context.Background(), w.App.Stores.Work, req); err != nil {
		t.Fatal(err)
	}
	seedQueue(t, w, `INSERT INTO notify_queue (kind, req_id, subject, message, created_at) VALUES ('remind', 'R1', 'R1', ?, 't')`, "HOLDNOTICE\n"+longLines(70))
	seedQueue(t, w, `INSERT INTO notify_queue (kind, req_id, subject, message, created_at) VALUES ('remind', 'R1', 'R1', ?, 't')`, "POISONNOTICE")
	seedQueue(t, w, `INSERT INTO asks (id, req_id, h_item, subject, what, changes, checked, options, recommended, sent_at, deadline)
		VALUES ('Q-tg-1', 'R1', 'H1', 'R1', ?, 'c', 'k', '[{"id":"a","label":"a"},{"id":"b","label":"b"}]', 'a', 't', 't')`, "ASKWHAT\n"+longLines(60))
	tg.Refuse("POISONNOTICE")
	tg.Fail(429, "Too Many Requests: retry after 3", 3)

	n, _, err := w.App.SetupNotify(w.Cfg)
	if err != nil || n == nil {
		t.Fatalf("notification is off: %v", err)
	}
	w.App.AttachCIKit(n)
	ctx, cancel := context.WithCancel(context.Background())
	wait := n.Start(ctx)
	defer func() { cancel(); wait() }()
	sv := Serve(t, w.App, w.Cfg, w.Clk, time.Hour, nil)
	// The first tick sends the CI reminder through the same paced sender the
	// pump is using: the clock has to move for it to finish.
	got := false
	untilSent(t, w, func() bool {
		select {
		case <-sv.Ticks:
			got = true
		default:
		}
		return got
	})

	untilSent(t, w, func() bool {
		return len(tg.Sent()) >= 3 && tg.Attempts("POISONNOTICE") >= 1 && tgParts(tg, "ASKWHAT") > 0 && tgParts(tg, "HOLDNOTICE") > 0
	})
	// More ticks of the pump and of the loop: nothing is sent or tried again.
	before, tries := len(tg.Sent()), tg.Attempts("POISONNOTICE")
	for i := 0; i < 6; i++ {
		sv.Step(time.Hour)
		for j := 0; j < 100; j++ { // let the pump's tick and its paced sends run
			w.Clk.AdvanceToNext(tgPump)
			runtime.Gosched()
		}
	}
	sv.Stop()

	if got := tg.Rejected(); len(got) != 0 {
		t.Errorf("the daemon broke Telegram's rules: %v", got)
	}
	if got := len(tg.Sent()); got != before {
		t.Errorf("%d messages after the wait, %d before: something was sent again: %s\n%s", got, before, brief(tg.Sent()), sv.Out.String())
	}
	if got := tg.Attempts("POISONNOTICE"); got != tries || tries != 1 {
		t.Errorf("a refused notice was tried %d times (%d before the wait), want once", got, tries)
	}
	checkTelegramDelivery(t, tg)
}

// brief lists the first characters of each message.
func brief(msgs []TelegramMsg) string {
	var b strings.Builder
	for _, m := range msgs {
		fmt.Fprintf(&b, "[%.24q] ", m.Text)
	}
	return b.String()
}

// tgParts counts the accepted parts of the message that carries marker in its
// first part.
func tgParts(tg *FakeTelegram, marker string) int {
	for i, m := range tg.Sent() {
		if strings.Contains(m.Text, marker) {
			return len(partsFrom(tg.Sent()[i:]))
		}
	}
	return 0
}

// partsFrom takes the run of messages "（k/n）" that starts at msgs[0] and ends at
// part n.
func partsFrom(msgs []TelegramMsg) []TelegramMsg {
	var k, n int
	if _, err := fmt.Sscanf(msgs[0].Text, "（%d/%d）", &k, &n); err != nil || k != 1 || len(msgs) < n {
		return nil
	}
	return msgs[:n]
}

func checkTelegramDelivery(t *testing.T, tg *FakeTelegram) {
	t.Helper()
	var reminders int
	for _, m := range tg.Sent() {
		if strings.Contains(m.Text, "每天提醒一次") {
			reminders++
			if strings.HasPrefix(m.Text, "（") {
				t.Errorf("the short CI reminder was split: %.60q", m.Text)
			}
		}
	}
	if reminders != 1 {
		t.Errorf("%d CI reminders, want 1", reminders)
	}
	for _, marker := range []string{"HOLDNOTICE", "ASKWHAT"} {
		var parts []TelegramMsg
		for i, m := range tg.Sent() {
			if strings.Contains(m.Text, marker) {
				parts = partsFrom(tg.Sent()[i:])
			}
		}
		if len(parts) < 2 {
			t.Fatalf("%s was not delivered as a run of parts", marker)
		}
		for i, m := range parts {
			if want := fmt.Sprintf("（%d/%d）\n", i+1, len(parts)); !strings.HasPrefix(m.Text, want) {
				t.Errorf("%s part %d starts %.20q, want %q", marker, i+1, m.Text, want)
			}
			last := i == len(parts)-1
			if wantButtons := marker == "ASKWHAT" && last; (len(m.Buttons) > 0) != wantButtons {
				t.Errorf("%s part %d has buttons %v (buttons belong on the last part of the ask only)", marker, i+1, m.Buttons)
			}
		}
	}
	for _, m := range tg.Sent() {
		if strings.Contains(m.Text, "POISONNOTICE") {
			t.Errorf("the refused notice was accepted: %.40q", m.Text)
		}
	}
}
