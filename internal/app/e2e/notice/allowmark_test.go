package notice

import (
	"context"
	"database/sql"
	"maps"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/app"
	. "github.com/andrewrong/foreman/internal/app/e2e/kit"
	"github.com/andrewrong/foreman/internal/clock"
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

// test:allow-mark-taken-back-before-the-merge (D-720): the owner lets a line
// through, its pull request is open, and he then says it is real: the merge
// stops, the line cannot be pushed again, and since foreman never rewrites a
// pushed branch the path ends at the owner, with nothing on the default branch.
func TestAllowMarkTakenBackBeforeTheMerge(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	q := NewScriptQueue(t)
	value, secret := testkit.FakeSecret()
	marked := strings.TrimSuffix(secret, "\n") + " # gitleaks:allow\n"
	files := OkFiles()
	files["cfg.txt"] = marked
	q.Push(api.RoleCoder, CoderCommits("implement Sum", files))
	q.Push(api.RoleCoder, CoderCommits("keep the config", map[string]string{"note.txt": "kept\n"}))
	for i := range 4 { // the coder removes it from the files; the pushed commits keep it
		q.Push(api.RoleCoder, CoderCommits("remove the config", map[string]string{"cfg.txt": strings.Repeat("empty\n", i+1)}))
	}
	for range 5 {
		q.Push(api.RoleReviewer, ReviewerSays("approve", "sum.go", 3))
	}
	f := NewFixture(t)
	clk := clock.NewFake(time.Unix(1_800_000_000, 0))
	gh, ghURL := NewFakeGitHub(t, func(branch string) string { return f.RemoteSHA("refs/heads/" + branch) })
	cfg := f.Config(clk, ghURL, nil)
	cfg.ScriptFor, cfg.SessionMaxTurns, cfg.Leaks = q.Pick, 50, nil
	tg := NewFakeTelegram(t, clk)
	tg.Configure(t, &cfg)
	cfg.TelegramMinInterval = -1
	a, err := app.Compose(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.Close() })
	InsertBlueprintReq(t, a)
	DriveBlueprint(t, a, clk, 120, "hold_privacy")
	n, _, err := a.SetupNotify(cfg)
	if err != nil || n == nil {
		t.Fatalf("notify: %v", err)
	}
	bot, stop := context.WithCancel(ctx)
	wait := n.Start(bot)
	defer func() { stop(); wait() }()
	tg.Tap(sentButton(t, tg, "mark_ok"), "the question")
	tg.NextEdit(t)
	DriveBlueprint(t, a, clk, 120, "merging")
	tg.Tap(sentButton(t, tg, "mark_real"), "the question")
	if reply := tg.NextEdit(t); !strings.Contains(reply, "已经推送") || !strings.Contains(reply, "更换") {
		t.Errorf("reply %q", reply)
	}
	if got := a.GateLines(); strings.Contains(strings.Join(got, "\n"), "已放行") {
		t.Errorf("still approved: %q", got)
	}
	contexts := map[string]string{}
	DriveBlueprint(t, a, clk, 300, "handed_off", CollectContexts(f, contexts))
	if all := strings.Join(slices.Collect(maps.Values(contexts)), "\n"); !strings.Contains(all, "is real") {
		t.Error("no coder was told that the line is real")
	}
	if n := gh.Count("PUT /repos/acme/widgets/pulls/7/merge"); n != 0 {
		t.Errorf("%d merge requests", n)
	}
	if out := testkit.Git(t, f.Remote, "log", "-p", "main"); strings.Contains(out, value) {
		t.Error("the line is on the default branch")
	}
}

// test:allow-mark-on-an-endless-key-cannot-be-approved (D-721): the coder marks
// a private key without an END line and swaps its body; the owner gets the
// reason and no way to let it through.
func TestAllowMarkOnAnEndlessKeyCannotBeApproved(t *testing.T) {
	t.Parallel()
	q := NewScriptQueue(t)
	value, _ := testkit.FakeSecret()
	key := func(body string) string {
		return "-----BEGIN PRIVATE " + "KEY----- # gitleaks:allow\n" + body + "\n"
	}
	files := OkFiles()
	files["cfg.txt"] = key("harmless")
	q.Push(api.RoleCoder, CoderCommits("implement Sum", files))
	q.Push(api.RoleCoder, CoderCommits("keep the config", map[string]string{"cfg.txt": key(value)}))
	_, a, clk, _ := WorldTuned(t, q, func(c *app.Config) { c.SessionMaxTurns, c.Leaks = 50, nil })
	InsertBlueprintReq(t, a)
	DriveBlueprint(t, a, clk, 120, "hold_privacy")
	var what, options string
	if err := a.Stores.Work.Read(context.Background(), func(tx *sql.Tx) error {
		return tx.QueryRow(`SELECT what, options FROM asks WHERE req_id = ? AND status = 'open'`, ReqID).Scan(&what, &options)
	}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(what, "- cfg.txt 第 1 行（类型：private-key）") || !strings.Contains(what, "找不到私钥的结尾") || strings.Contains(what, value) {
		t.Errorf("question: %q", what)
	}
	if strings.Contains(options, "mark_ok") || !strings.Contains(options, "mark_real") {
		t.Errorf("options: %s", options)
	}
}
