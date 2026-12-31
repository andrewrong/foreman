package notice

import (
	"context"
	"database/sql"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/app"
	. "github.com/andrewrong/foreman/internal/app/e2e/kit"
	"github.com/andrewrong/foreman/internal/harness/api"
	"github.com/andrewrong/foreman/internal/harness/scripted"
	"github.com/andrewrong/foreman/internal/testkit"
)

// test:allow-mark-needs-the-owner (D-709): a marked secret gets one rework
// round, then one question; a command-line answer is not the owner's, his tap
// lets the line through every gate and `foreman status` lists it.
func TestAllowMarkNeedsTheOwner(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	q := NewScriptQueue(t)
	value, secret := testkit.FakeSecret()
	marked := strings.TrimSuffix(secret, "\n") + " # gitleaks:allow\n"
	// Another value on the same line of an earlier commit: the question must show
	// both, since one tap lets both through (D-718).
	other := value[9:] + value[:9]
	earlier := strings.ReplaceAll(marked, value, other)
	first := CoderCommits("implement Sum", OkFiles())
	first.Actions = slices.Insert(first.Actions, len(first.Actions)-2,
		scripted.Action{Write: &scripted.Write{Path: "cfg.txt", Content: earlier}},
		scripted.Action{Git: []string{"add", "-A"}},
		scripted.Action{Git: []string{"commit", "-q", "--no-verify", "-m", "add config"}})
	q.Push(api.RoleCoder, first)
	// The one rework round leaves the mark and the earlier commit: the path ends
	// at the owner.
	again := CoderCommits("keep the config", map[string]string{"cfg.txt": marked})
	q.Push(api.RoleCoder, again)
	q.Push(api.RoleReviewer, ReviewerSays("approve", "sum.go", 3))
	var tg *FakeTelegram
	var cfg app.Config
	f, a, clk, _ := WorldTuned(t, q, func(c *app.Config) {
		c.SessionMaxTurns, c.Leaks = 50, nil
		tg = NewFakeTelegram(t, c.Clock)
		tg.Configure(t, c)
		c.TelegramMinInterval = -1
		cfg = *c
	})
	InsertBlueprintReq(t, a)
	DriveBlueprint(t, a, clk, 120, "hold_privacy")
	var id, what string
	if err := a.Stores.Work.Read(ctx, func(tx *sql.Tx) error {
		return tx.QueryRow(`SELECT id, what FROM asks WHERE req_id = ? AND status = 'open'`, ReqID).Scan(&id, &what)
	}); err != nil {
		t.Fatal(err)
	}
	if strings.Count(what, "- cfg.txt 第 1 行，同一位置有 2 种不同的内容") != 2 || strings.Contains(what, value) || strings.Contains(what, other) {
		t.Errorf("question: %q", what)
	}
	if _, err := a.Answer(ctx, id, "mark_ok", "", ""); err == nil || !strings.Contains(err.Error(), "owner") {
		t.Fatalf("a command-line answer: %v", err)
	}
	// The owner's tap, through the bot.
	n, _, err := a.SetupNotify(cfg)
	if err != nil || n == nil {
		t.Fatalf("notify: %v", err)
	}
	bot, stop := context.WithCancel(ctx)
	wait := n.Start(bot)
	defer func() { stop(); wait() }()
	tg.Tap(sentButton(t, tg, "mark_ok"), what)
	tg.NextEdit(t)
	DriveBlueprint(t, a, clk, 120, "done")
	if out := testkit.Git(t, f.Remote, "log", "-p", "--all"); !strings.Contains(out, value) {
		t.Error("the approved line did not reach the remote")
	}
	if got := strings.Join(a.GateLines(), "\n"); strings.Count(got, "已放行：cfg.txt 第 1 行") != 2 || strings.Contains(got, value) {
		t.Errorf("status: %q", got)
	}
}

// sentButton spins until a message with a button of option has been sent and
// returns the button's data.
func sentButton(t *testing.T, tg *FakeTelegram, option string) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second) // hang-guard
	defer cancel()
	for ctx.Err() == nil {
		for _, m := range tg.Sent() {
			for _, b := range m.Buttons {
				if strings.Contains(b, option) {
					return b
				}
			}
		}
		runtime.Gosched()
	}
	t.Fatalf("no %s button sent", option)
	return ""
}
