package client

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/api/server"
	"github.com/andrewrong/foreman/internal/spec/model"
	"github.com/andrewrong/foreman/internal/testkit"
)

// serveCommands serves src on a socket under a short temp home and returns the
// socket path.
func serveCommands(t *testing.T, src server.Source) string {
	t.Helper()
	home, err := os.MkdirTemp(testkit.ShortRoot(), "fmc")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(home) })
	if err := os.MkdirAll(filepath.Join(home, "db"), 0o700); err != nil {
		t.Fatal(err)
	}
	ln, err := server.Listen(home)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); _ = server.Serve(ctx, ln, src.Handler()) }()
	t.Cleanup(func() { cancel(); <-done })
	return server.SocketPath(home)
}

// D-110 3: resume, cancel and resume-all reach the daemon's handlers over the
// socket; a refusal comes back as an error; with no daemon they refuse.
func TestCommandsOverSocket(t *testing.T) {
	var got []string
	sock := serveCommands(t, server.Source{
		Resume: func(_ context.Context, req, _ string) (string, error) {
			got = append(got, "resume "+req)
			return "resumed " + req, nil
		},
		Cancel: func(_ context.Context, req string) (string, error) {
			if req == "R-x-9" {
				return "", errors.New("R-x-9 不存在或已结束")
			}
			got = append(got, "cancel "+req)
			return "cancelled " + req, nil
		},
		ResumeAll: func(context.Context) (string, error) { got = append(got, "resume-all"); return "breaker closed", nil },
	})
	ctx := context.Background()
	if msg, err := Resume(ctx, sock, "R-x-1", ""); err != nil || msg != "resumed R-x-1" {
		t.Errorf("resume: %q %v", msg, err)
	}
	if msg, err := Cancel(ctx, sock, "R-x-2"); err != nil || msg != "cancelled R-x-2" {
		t.Errorf("cancel: %q %v", msg, err)
	}
	if _, err := Cancel(ctx, sock, "R-x-9"); err == nil || !strings.Contains(err.Error(), "不存在或已结束") {
		t.Errorf("a refusal is not reported: %v", err)
	}
	if msg, err := ResumeAll(ctx, sock); err != nil || msg != "breaker closed" {
		t.Errorf("resume-all: %q %v", msg, err)
	}
	if want := "resume R-x-1,cancel R-x-2,resume-all"; strings.Join(got, ",") != want {
		t.Errorf("handlers called %q, want %q", got, want)
	}

	dead := filepath.Join(filepath.Dir(sock), "gone.sock")
	for name, call := range map[string]func() error{
		"resume":     func() error { _, err := Resume(ctx, dead, "R-x-1", ""); return err },
		"cancel":     func() error { _, err := Cancel(ctx, dead, "R-x-1"); return err },
		"resume-all": func() error { _, err := ResumeAll(ctx, dead); return err },
	} {
		if err := call(); !errors.Is(err, ErrDaemonDown) {
			t.Errorf("%s without a daemon: %v, want ErrDaemonDown", name, err)
		}
	}
}

// An endpoint the daemon has no handler for answers 501, not a panic.
func TestCommandWithoutHandlerIsRefused(t *testing.T) {
	sock := serveCommands(t, server.Source{})
	if _, err := Resume(context.Background(), sock, "R-x-1", ""); err == nil || !strings.Contains(err.Error(), "501") {
		t.Errorf("got %v, want a 501 refusal", err)
	}
}

// D-110 1 and 2: an open breaker is the first thing `foreman status` shows;
// technical holds are listed under their own heading, not under the owner's.
func TestStatusRenderBreakerAndDevHolds(t *testing.T) {
	st := fixture()
	if got := Render(st, time.UTC); strings.Contains(got, "全局熔断") || strings.Contains(got, "等待开发会话") {
		t.Errorf("sections shown without cause:\n%s", got)
	}
	st.Breaker = "模型鉴权失败（Not logged in，项目 a）"
	st.Waiting = []server.Wait{
		{Kind: "ask", ReqID: "R-a-1", Ref: "Q-a-1 H7", Text: "infra at cap", Dev: true},
		{Kind: "ask", ReqID: "R-a-2", Ref: "Q-a-2 H1", Text: "budget"},
	}
	got := Render(st, time.UTC)
	i, j := strings.Index(got, "daemon:"), strings.Index(got, "全局熔断：模型鉴权失败（Not logged in，项目 a），所有项目暂停派发")
	if j < 0 || j < i || j > strings.Index(got, "startup checks") {
		t.Errorf("breaker line missing or not on top:\n%s", got)
	}
	owner := strings.Index(got, "waiting on owner (1)")
	dev := strings.Index(got, "等待开发会话（1）")
	if owner < 0 || dev < owner || strings.Index(got, "Q-a-2 H1") > dev || strings.Index(got, "Q-a-1 H7") < dev {
		t.Errorf("holds under the wrong heading:\n%s", got)
	}
}

// D-134 4: the waiting-on-owner section carries what Telegram leaves out: the
// facts with their sources and the inferred statements.
func TestStatusRenderShowsAskFacts(t *testing.T) {
	st := fixture()
	st.Waiting = []server.Wait{{Kind: "ask", ReqID: "R-a-2", Ref: "Q-a-2 H1", Text: "w", Category: "B", Title: "Run the backfill?",
		Situation: "Old rows are empty.", Options: []model.AskOption{{ID: "resume", Label: "Run it", Effect: "Backfills once."}},
		Facts:    []model.AskFact{{Text: "40k rows lack the value", Source: "query: count"}},
		Inferred: []string{"the backfill is idempotent"}}}
	got := Render(st, time.UTC)
	for _, want := range []string{"[B 数据] Run the backfill?", "现状：Old rows are empty.", "选项 resume：Run it — Backfills once.",
		"事实：40k rows lack the value（来源：query: count）", "推断：the backfill is idempotent"} {
		if !strings.Contains(got, want) {
			t.Errorf("status lacks %q:\n%s", want, got)
		}
	}
}

// test:req-after-command-and-status-text (D-188): `foreman req after` reaches the
// daemon's handler with the requirement and every prerequisite; a refusal comes
// back as an error; status text says which requirement each one waits for.
func TestReqAfterCommandAndStatusText(t *testing.T) {
	var gotOp, gotReq string
	var gotAfter []string
	sock := serveCommands(t, server.Source{ReqAfter: func(_ context.Context, op, req string, after []string) (string, error) {
		if len(after) == 1 && after[0] == "R-x-9" {
			return "", errors.New("after: \"R-x-9\" does not exist")
		}
		gotOp, gotReq, gotAfter = op, req, after
		return "ok", nil
	}})
	ctx := context.Background()
	if _, err := ReqAfter(ctx, sock, "rm", "R-x-41", []string{"R-x-33", "R-x-34"}); err != nil || gotOp != "rm" || gotReq != "R-x-41" || len(gotAfter) != 2 {
		t.Errorf("ReqAfter: %v, got %s %v", err, gotReq, gotAfter)
	}
	if _, err := ReqAfter(ctx, sock, "add", "R-x-41", []string{"R-x-9"}); err == nil || !strings.Contains(err.Error(), "does not exist") {
		t.Errorf("a refusal must come back: %v", err)
	}
	st := server.Status{Now: time.Unix(1_800_000_000, 0), Requirements: []server.Req{
		{ID: "R-x-41", Phase: "building", WaitFor: []string{"R-x-33"}, Gone: []string{"R-x-7"}, WaitedBy: []string{"R-x-50"}}}}
	out := Render(st, time.UTC)
	for _, want := range []string{"等待 R-x-33 合并", "被 R-x-50 等待", "前置 R-x-7 已放弃或不存在"} {
		if !strings.Contains(out, want) {
			t.Errorf("status lacks %q:\n%s", want, out)
		}
	}
}

// TestCommandTimeoutLongOnlyForL0Try: an ordinary command gives up after 5
// minutes, and only l0 try, which runs a whole health check, waits 30 (D-324).
func TestCommandTimeoutLongOnlyForL0Try(t *testing.T) {
	t.Parallel()
	for _, p := range []string{server.ResumePath, server.CancelPath, server.AsksPath} {
		if got := commandTimeout(p); got != 5*time.Minute {
			t.Errorf("%s: timeout %v, want 5m0s", p, got)
		}
	}
	if got := commandTimeout(server.L0TryPath); got != 30*time.Minute {
		t.Errorf("l0 try: timeout %v, want 30m0s", got)
	}
}

// test:onboard-command-waits-for-rehearsal (D-643): foreman onboard runs the
// rehearsal before its report, so it waits as long as onboard rehearse does.
func TestOnboardCommandWaitsForRehearsal(t *testing.T) {
	t.Parallel()
	if got := commandTimeout(server.OnboardPath); got != 30*time.Minute {
		t.Errorf("onboard: timeout %v, want 30m0s", got)
	}
}
