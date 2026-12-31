package e2e

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/app"
	. "github.com/andrewrong/foreman/internal/app/e2e/kit"
	"github.com/andrewrong/foreman/internal/harness/api"
	"github.com/andrewrong/foreman/internal/harness/scripted"
	"github.com/andrewrong/foreman/internal/testkit"
	"github.com/andrewrong/foreman/internal/workspace/leaks"
	"github.com/andrewrong/privguard"
)

// TestBlueprintPrivacyGateRunsRecorded: the check stage's scan and the push
// gate of a requirement each leave a record naming the requirement; the check
// stage's names the step (D-692).
// D-704: the first coder commits, past the hooks, a secret only gitleaks
// rejects; the gate refuses, the coder rewrites, and the requirement branch
// after the squash neither holds it nor reaches the dirty commit.
func TestBlueprintPrivacyGateRunsRecorded(t *testing.T) {
	t.Parallel()
	q := NewScriptQueue(t)
	// Built at run time: only gitleaks' generic rule rejects it.
	value, secret := testkit.FakeSecret()
	dirty := CoderCommits("implement Sum", OkFiles())
	dirty.Actions = slices.Insert(dirty.Actions, len(dirty.Actions)-2,
		scripted.Action{Write: &scripted.Write{Path: "cfg.txt", Content: secret}},
		scripted.Action{Git: []string{"add", "-A"}},
		scripted.Action{Git: []string{"commit", "-q", "--no-verify", "-m", "add config"}})
	fixed := CoderCommits("drop the config", map[string]string{"cfg.txt": "none\n"})
	fixed.Actions = slices.Insert(fixed.Actions, 0, scripted.Action{Git: []string{"reset", "-q", "--soft", "HEAD~1"}})
	q.Push(api.RoleCoder, dirty)
	q.Push(api.RoleCoder, fixed)
	q.Push(api.RoleReviewer, ReviewerSays("approve", "sum.go", 3))
	var mu sync.Mutex
	var lines []string
	f, a, clk, _ := WorldTuned(t, q, func(c *app.Config) {
		c.SessionMaxTurns = 50
		c.Leaks = nil // the real gitleaks
		c.Logf = func(format string, args ...any) {
			if s := fmt.Sprintf(format, args...); strings.HasPrefix(s, "privacy gate: ") {
				mu.Lock()
				defer mu.Unlock()
				lines = append(lines, s)
			}
		}
	})
	InsertBlueprintReq(t, a)
	DriveBlueprint(t, a, clk, 120, "done")
	mu.Lock()
	defer mu.Unlock()
	var checked, pushed bool
	refused := ""
	for _, l := range lines {
		if !strings.Contains(l, "project=p requirement="+ReqID+" ") {
			t.Errorf("record = %q", l)
		}
		if strings.Contains(l, "result=refused") && refused == "" {
			_, after, _ := strings.Cut(l, "commit=")
			refused, _, _ = strings.Cut(after, " ")
			continue
		}
		if !strings.Contains(l, "result=clean") {
			t.Errorf("record = %q", l)
		}
		if strings.Contains(l, " step= ") {
			pushed = true
		} else {
			checked = true
		}
	}
	if !checked || !pushed || refused == "" {
		t.Fatalf("check stage recorded %v, push recorded %v, refused %q: %q", checked, pushed, refused, lines)
	}
	integ := a.Projects[0].Integ.Path
	if out := testkit.Git(t, integ, "log", "-p", "foreman/"+ReqID); strings.Contains(out, value) || !strings.Contains(out, "cfg.txt") {
		t.Errorf("the requirement branch holds the refused content, or not the rewrite:\n%s", out)
	}
	if out := testkit.Git(t, integ, "rev-list", "foreman/"+ReqID); strings.Contains(out, refused) {
		t.Errorf("the requirement branch reaches the dirty commit %s", refused)
	}
	if out := testkit.Git(t, f.Remote, "log", "-p", "--all"); strings.Contains(out, value) {
		t.Error("the refused content reached the remote")
	}
}

// test:push-refuses-a-gitleaks-finding (D-704): the composed daemon's push
// gate, on content that reached the integration directory without a check,
// refuses what only gitleaks rejects and sends nothing.
func TestPushRefusesAGitleaksFinding(t *testing.T) {
	t.Parallel()
	f, a, _, _ := WorldTuned(t, NewScriptQueue(t), func(c *app.Config) { c.Leaks = nil })
	_, secret := testkit.FakeSecret()
	integ := a.Projects[0].Integ.Path
	testkit.Git(t, integ, "checkout", "-q", "-b", "foreman/R-x", "refs/remotes/mirror/main")
	testkit.WriteFiles(t, integ, map[string]string{"cfg.txt": secret})
	testkit.Git(t, integ, "add", "-A")
	testkit.Git(t, integ, "commit", "-q", "-m", "add config")

	err := a.Projects[0].Integ.Push(context.Background(), "R-x")
	if !slices.ContainsFunc(a.StartupLines(), func(l string) bool { return strings.Contains(l, "gitleaks "+leaks.Version) }) {
		t.Errorf("status does not say the gate can run gitleaks: %q", a.StartupLines())
	}
	var refused *privguard.Refusal
	if !errors.As(err, &refused) || !strings.Contains(refused.Report("push"), "generic-api-key [gitleaks]") {
		t.Fatalf("push: %v, want a gitleaks refusal", err)
	}
	if refs := testkit.Git(t, f.Remote, "for-each-ref", "refs/heads/foreman"); refs != "" {
		t.Errorf("the branch was pushed: %s", refs)
	}
}

// test:allow-mark-needs-the-owner (D-709): a marked secret gets one rework
// round, then one question; a command-line answer is not the owner's, his tap
// lets the line through every gate and `foreman status` lists it.
func TestAllowMarkNeedsTheOwner(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	q := NewScriptQueue(t)
	value, secret := testkit.FakeSecret()
	marked := map[string]string{"cfg.txt": strings.TrimSuffix(secret, "\n") + " # gitleaks:allow\n"}
	bare := map[string]string{"cfg.txt": secret}
	first := CoderCommits("implement Sum", OkFiles())
	first.Actions = slices.Insert(first.Actions, len(first.Actions)-2,
		scripted.Action{Write: &scripted.Write{Path: "cfg.txt", Content: bare["cfg.txt"]}},
		scripted.Action{Git: []string{"add", "-A"}},
		scripted.Action{Git: []string{"commit", "-q", "--no-verify", "-m", "add config"}})
	q.Push(api.RoleCoder, first)
	// The refused bare secret, then a mark on it, then nothing new: the usual
	// path ends at the owner, not at a repeated failure.
	for range 2 {
		again := CoderCommits("keep the config", marked)
		again.Actions = slices.Insert(again.Actions, 0, scripted.Action{Git: []string{"reset", "-q", "--soft", "HEAD~1"}})
		q.Push(api.RoleCoder, again)
	}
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
	if !strings.Contains(what, "cfg.txt 第 1 行") || strings.Contains(what, value) {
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
	if got := strings.Join(a.GateLines(), "\n"); !strings.Contains(got, "cfg.txt 第 1 行") || strings.Contains(got, value) {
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
