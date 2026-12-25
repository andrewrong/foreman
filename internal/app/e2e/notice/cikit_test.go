package notice

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/app"
	. "github.com/andrewrong/foreman/internal/app/e2e/kit"
)

const (
	docsJob    = "  docs:\n    runs-on: ubuntu-latest\n    steps:\n      - run: make docs\n"
	brokenYAML = "jobs: [unclosed\n  : : :\n"
)

// test:ci-kit-daemon (D-192): the resident loop reads the workflow files of
// the project through the forge, tells the owner of the gaps once a day and of
// an inventory change once, and a restart does not repeat any of it. A project
// that was onboarded before the gaps appeared stays served.
func TestCiKitDaemon(t *testing.T) {
	t.Parallel()
	w := NewCIWorld(t, NoSeed)
	sv := Serve(t, w.App, w.Cfg, w.Clk, time.Hour, nil)
	<-sv.Ticks // the first tick reads at once
	got := w.Chat.All()
	if len(got) != 1 || !strings.Contains(got[0], "每天提醒一次") || !strings.Contains(got[0], "ci.yml") {
		t.Fatalf("first tick sent %q, want one daily reminder naming ci.yml", got)
	}
	before := w.Reads()
	sv.Step(time.Hour)
	if w.Reads() != before+1 {
		t.Errorf("workflow reads %d -> %d after an hour, want one more (through the forge)", before, w.Reads())
	}
	if n := len(w.Chat.All()); n != 1 {
		t.Fatalf("an hour later %d messages, want still 1", n)
	}
	sv.Step(24 * time.Hour)
	if n := w.Chat.Count("每天提醒一次"); n != 2 {
		t.Fatalf("a day later %d reminders, want 2: %q", n, w.Chat.All())
	}

	w.Gh.Set(func() { w.Gh.Workflows["ci.yml"] += docsJob })
	sv.Step(time.Hour)
	if n := w.Chat.Count("清单有变化"); n != 1 {
		t.Fatalf("after the change %d change notices, want 1: %q", n, w.Chat.All())
	}
	total := len(w.Chat.All())
	sv.Step(time.Hour)
	if n := len(w.Chat.All()); n != total {
		t.Fatalf("the tick after the change notice sent %q", w.Chat.All()[total:])
	}
	sv.Stop()

	w.Restart()
	sv = Serve(t, w.App, w.Cfg, w.Clk, time.Hour, nil)
	<-sv.Ticks
	sv.Step(time.Hour)
	sv.Step(time.Hour)
	if n := len(w.Chat.All()); n != total {
		t.Fatalf("after a restart the kit sent %q again", w.Chat.All()[total:])
	}
	if !w.App.Onboard.Served("p") {
		t.Error("the onboarded project is not served after the restart with gaps")
	}
	sv.Stop()
}

// Failures of the read (server error, rate limit, no directory, unparseable
// file) never fail a tick, never stop the project and tell the owner at most
// once; recovery is silent.
func TestCiKitDaemonFailureModesNeverSpam(t *testing.T) {
	t.Parallel()
	w := NewCIWorld(t, NoSeed)
	sv := Serve(t, w.App, w.Cfg, w.Clk, time.Hour, nil) // a tick error fails the test (serve)
	<-sv.Ticks
	if n := len(w.Chat.All()); n != 1 {
		t.Fatalf("first tick sent %d messages, want the one reminder", n)
	}
	base := w.Chat.All()

	for _, status := range []int{500, 403} {
		w.Gh.Set(func() { w.Gh.WorkflowFail = status })
		reads := w.Reads()
		sv.Step(time.Hour)
		sv.Step(time.Hour)
		if w.Reads() == reads {
			t.Errorf("status %d: the kit did not try to read", status)
		}
		if got := w.Chat.All(); len(got) != len(base) {
			t.Fatalf("status %d: read failure told the owner %q", status, got[len(base):])
		}
	}
	w.Gh.Set(func() { w.Gh.WorkflowFail = 0 })
	sv.Step(time.Hour)
	if got := w.Chat.All(); len(got) != len(base) {
		t.Fatalf("recovery told the owner %q", got[len(base):])
	}

	w.Gh.Set(func() { w.Gh.Workflows["bad.yml"] = brokenYAML })
	sv.Step(time.Hour)
	if n := w.Chat.Count("读不懂"); n != 1 {
		t.Fatalf("parse error told %d times, want 1: %q", n, w.Chat.All())
	}
	sv.Step(time.Hour)
	sv.Step(time.Hour)
	if n := w.Chat.Count("读不懂"); n != 1 {
		t.Fatalf("parse error repeated: %d times", n)
	}
	w.Gh.Set(func() { delete(w.Gh.Workflows, "bad.yml") })
	sv.Step(time.Hour)
	if n := len(w.Chat.All()); n != len(base)+1 {
		t.Fatalf("fixing the file told the owner %q", w.Chat.All()[len(base)+1:])
	}

	// No workflow directory (404) is an empty repository: told as a change
	// once, never as an error.
	w.Gh.Set(func() { w.Gh.WorkflowFail = 404 })
	sv.Step(time.Hour)
	sv.Step(time.Hour)
	if n := w.Chat.Count("清单有变化"); n > 1 {
		t.Fatalf("404 told %d change notices", n)
	}
	if !w.App.Onboard.Served("p") {
		t.Error("a failing read stopped the project")
	}
	sv.Stop()
}

// A requirement goes to done while every read of the workflow files fails.
func TestCiKitDaemonReadFailureDoesNotBlockRequirement(t *testing.T) {
	t.Parallel()
	w := NewCIWorld(t, Seed)
	w.Gh.Set(func() { w.Gh.WorkflowFail = 500 })
	sv := Serve(t, w.App, w.Cfg, w.Clk, app.DefaultTick, w.App.Sched.WaitSessions)
	<-sv.Ticks
	for i := 0; i < 200 && !w.AllDone(); i++ {
		sv.Step(app.DefaultTick)
	}
	if !w.AllDone() {
		t.Fatalf("requirement not done with the workflow read failing\n%s", sv.Out.String())
	}
	if got := w.Chat.All(); len(got) != 0 {
		t.Errorf("a failing read told the owner %q", got)
	}
	if w.Reads() < 2 {
		t.Errorf("only %d workflow reads happened, the kit did not retry", w.Reads())
	}
	sv.Stop()
}

// test:ci-kit-reminder-short-no-retry (D-192): a project with very many CI
// gaps gets a short reminder (far below Telegram's 4096 characters) that names
// where the full list is, and a reminder the chat refuses is attempted once
// that day, not on every tick.
func TestCiKitReminderShortNoRetry(t *testing.T) {
	t.Parallel()
	var wf strings.Builder
	wf.WriteString("name: CI\non:\n  pull_request:\njobs:\n")
	for i := 0; i < 120; i++ {
		fmt.Fprintf(&wf, "  job%03d:\n    runs-on: ubuntu-latest\n    steps:\n      - run: make target%03d\n", i, i)
	}
	w := NewCIWorld(t, NoSeed)
	w.Gh.Set(func() { w.Gh.Workflows = map[string]string{"ci.yml": wf.String()} })
	sv := Serve(t, w.App, w.Cfg, w.Clk, time.Hour, nil)
	<-sv.Ticks
	got := w.Chat.All()
	if len(got) != 1 {
		t.Fatalf("first tick sent %d messages, want one reminder", len(got))
	}
	if n := len([]rune(got[0])); n > 1500 || !strings.Contains(got[0], "还有 ") || !strings.Contains(got[0], "foreman onboard p") {
		t.Fatalf("reminder of %d chars lacks the tail or the command: %q", n, got[0])
	}
	sv.Stop()

	w2 := NewCIWorld(t, NoSeed)
	w2.Chat.Fail = true
	w2.Gh.Set(func() { w2.Gh.Workflows = map[string]string{"ci.yml": wf.String()} })
	sv = Serve(t, w2.App, w2.Cfg, w2.Clk, time.Hour, nil)
	<-sv.Ticks
	first := w2.Chat.Attempts()
	if first != 1 {
		t.Fatalf("first tick tried %d sends, want 1", first)
	}
	for i := 0; i < 5; i++ {
		sv.Step(time.Hour)
	}
	if n := w2.Chat.Attempts(); n != first {
		t.Fatalf("a refused reminder was retried: %d attempts after 5 more ticks", n)
	}
	sv.Step(24 * time.Hour)
	if n := w2.Chat.Attempts(); n != first+1 {
		t.Fatalf("a day later %d attempts, want %d", n, first+1)
	}
	sv.Stop()
}
