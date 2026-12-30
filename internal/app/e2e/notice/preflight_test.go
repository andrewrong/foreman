package notice

import (
	"context"
	"io"
	"strings"
	"testing"
	"time"

	. "github.com/andrewrong/foreman/internal/app/e2e/kit"
)

// test:preflight-blocks-and-hands-to-main (D-384): a project whose mise.toml
// declares a tool that cannot run fails its preflight on the daemon's health
// tick. The owner gets one FYI over Telegram that asks nothing of him, the main
// window gets one note, foreman status shows the failed preflight, and no coder
// session starts while it fails. A fix on the default branch (the tool gone)
// passes the next preflight, and the requirement then runs to done.
func TestPreflightBlocksDispatchAndHandsToMain(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := NewScenario(t)
	advance := func(mise string) {
		t.Helper()
		s.F.PushMain(map[string]string{"mise.toml": mise, "doc.go": "package sum\n"}, "toolchain")
		if err := s.App.Mirror.Update(ctx); err != nil {
			t.Fatal(err)
		}
		if _, ran := s.App.Rewarm(ctx, s.Cfg); !ran {
			t.Fatal("the new head was not warmed")
		}
	}
	advance("[tools]\nforeman-no-such-tool = \"1\"\n")
	if !s.App.HealthTick(ctx, io.Discard) {
		t.Fatal("no preflight ran on the first tick")
	}

	var note string
	Query(t, s.App, `SELECT from_window || '|' || text FROM main_notes WHERE status = 'open'`, &note)
	for _, want := range []string{"foreman|", "项目 p", "mise exec -- foreman-no-such-tool --version", "无需操作"} {
		if !strings.Contains(note, want) {
			t.Errorf("main-window note lacks %q:\n%s", want, note)
		}
	}
	var notes int
	Query(t, s.App, `SELECT COUNT(*) FROM main_notes`, &notes)
	if notes != 1 {
		t.Errorf("%d notes, want 1", notes)
	}
	if got := strings.Join(s.App.HealthLines(), "\n"); !strings.Contains(got, "项目 p 开工前自检：未通过") || !strings.Contains(got, "暂停派发") {
		t.Errorf("status lacks the failed preflight line:\n%s", got)
	}

	r := newRemindRigOn(t, s.App, s.Clk, s.Cfg)
	r.pump = r.startNotify()
	var fyi []string
	for _, m := range r.tick(time.Minute) {
		if strings.Contains(m.Text, "开工前自检") {
			fyi = append(fyi, m.Text)
		}
	}
	if len(fyi) != 1 || !strings.Contains(fyi[0], "你要做的：无需操作") {
		t.Fatalf("owner messages = %q, want one preflight FYI ending in the no-action line", fyi)
	}

	for i := 0; i < 15; i++ {
		s.Tick()
	}
	if runs := s.RunsOf("coder"); len(runs) != 0 {
		t.Fatalf("a coder session started while the preflight fails: %+v", runs)
	}
	// D-694: over a minute later the same head is checked once more; it still
	// fails, so the project stays held and nobody is told again.
	if !s.App.HealthTick(ctx, io.Discard) {
		t.Error("the failed head was not checked again after the backoff")
	}
	if s.App.HealthTick(ctx, io.Discard) {
		t.Error("the same head was checked again without waiting")
	}
	Query(t, s.App, `SELECT COUNT(*) FROM main_notes`, &notes)
	if got := strings.Join(s.App.HealthLines(), "\n"); notes != 1 || !strings.Contains(got, "开工前自检：未通过") {
		t.Errorf("after the retry: %d notes, status:\n%s", notes, got)
	}

	advance("[tools]\n")
	if !s.App.HealthTick(ctx, io.Discard) {
		t.Fatal("the preflight did not run on the toolchain change")
	}
	if got := strings.Join(s.App.HealthLines(), "\n"); !strings.Contains(got, "项目 p 开工前自检：通过") {
		t.Errorf("status after the fix:\n%s", got)
	}
	for i := 0; i < 200 && !s.AllDone(); i++ {
		s.Tick()
	}
	if !s.AllDone() {
		t.Fatalf("the requirement did not run to done after the preflight passed; rows %v", s.Rows)
	}
}
