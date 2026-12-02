package loop

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/app"
	. "github.com/andrewrong/foreman/internal/app/e2e/kit"
	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/config/schema"
)

const (
	ciWorkflow   = "name: CI\non:\n  pull_request:\njobs:\n  ci:\n    runs-on: ubuntu-latest\n    steps:\n      - run: make lint\n"
	docsJob      = "  docs:\n    runs-on: ubuntu-latest\n    steps:\n      - run: make docs\n"
	brokenYAML   = "jobs: [unclosed\n  : : :\n"
	workflowsGet = "GET /repos/acme/widgets/contents/.github/workflows"
)

// ciChat records what the CI kit sends to the owner.
type ciChat struct {
	mu    sync.Mutex
	sent  []string
	fail  bool // refuse every send like Telegram's "message is too long"
	tries int
}

func (c *ciChat) send(_ context.Context, text string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.tries++
	if c.fail {
		return errors.New("bad request, Bad Request: message is too long")
	}
	c.sent = append(c.sent, text)
	return nil
}

func (c *ciChat) attempts() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.tries
}

func (c *ciChat) all() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]string(nil), c.sent...)
}

func (c *ciChat) count(sub string) int {
	n := 0
	for _, s := range c.all() {
		if strings.Contains(s, sub) {
			n++
		}
	}
	return n
}

// ciWorld is one project whose [[ci]] rows the test controls: covered (every
// check of the fake repository has a waive row) when the daemon is composed, so
// the project is onboarded (OB-19), then uncovered so gaps exist.
type ciWorld struct {
	*Scenario
	covered atomic.Bool
	chat    *ciChat
}

func newCIWorld(t *testing.T, seed func(*testing.T, *app.App, clock.Clock)) *ciWorld {
	return newCIWorldTuned(t, seed, nil)
}

// newCIWorldTuned is newCIWorld with a last change to the daemon's config.
func newCIWorldTuned(t *testing.T, seed func(*testing.T, *app.App, clock.Clock), tune func(*app.Config)) *ciWorld {
	t.Helper()
	w := &ciWorld{chat: &ciChat{}}
	w.covered.Store(true)
	w.Scenario = NewScenarioTuned(t, seed, func(cfg *app.Config) {
		cfg.CILive = func(string) schema.Project {
			if !w.covered.Load() {
				return schema.Project{}
			}
			return schema.Project{CI: []schema.CICheck{
				{Workflow: "secrets.yml", Job: "scan", Waive: "runs only on GitHub"},
				{Workflow: "ci.yml", Job: "ci", Waive: "runs only on GitHub"},
			}}
		}
		if tune != nil {
			tune(cfg)
		}
	})
	if !w.App.Onboard.Served("p") {
		t.Fatal("fixture: the project with every CI check covered is not served")
	}
	w.App.SetCIKitNotify(w.chat.send, nil)
	// The repository gains a CI workflow nobody wrote a row for.
	w.covered.Store(false)
	w.Gh.Set(func() { w.Gh.Workflows = map[string]string{"ci.yml": ciWorkflow} })
	return w
}

// restart is a new daemon process on the same home and the same fake GitHub.
func (w *ciWorld) restart() {
	w.T.Helper()
	if err := w.App.Close(); err != nil {
		w.T.Fatal(err)
	}
	a, err := app.Compose(context.Background(), w.Cfg)
	if err != nil {
		w.T.Fatal(err)
	}
	w.T.Cleanup(func() { a.Close() })
	a.SetCIKitNotify(w.chat.send, nil)
	w.App = a
}

func (w *ciWorld) reads() int { return w.Gh.Count(workflowsGet) }

// test:ci-kit-daemon (D-192): the resident loop reads the workflow files of
// the project through the forge, tells the owner of the gaps once a day and of
// an inventory change once, and a restart does not repeat any of it. A project
// that was onboarded before the gaps appeared stays served.
func TestCiKitDaemon(t *testing.T) {
	t.Parallel()
	w := newCIWorld(t, noSeed)
	sv := serve(t, w.App, w.Cfg, w.Clk, time.Hour, nil)
	<-sv.ticks // the first tick reads at once
	got := w.chat.all()
	if len(got) != 1 || !strings.Contains(got[0], "每天提醒一次") || !strings.Contains(got[0], "ci.yml") {
		t.Fatalf("first tick sent %q, want one daily reminder naming ci.yml", got)
	}
	before := w.reads()
	sv.step(time.Hour)
	if w.reads() != before+1 {
		t.Errorf("workflow reads %d -> %d after an hour, want one more (through the forge)", before, w.reads())
	}
	if n := len(w.chat.all()); n != 1 {
		t.Fatalf("an hour later %d messages, want still 1", n)
	}
	sv.step(24 * time.Hour)
	if n := w.chat.count("每天提醒一次"); n != 2 {
		t.Fatalf("a day later %d reminders, want 2: %q", n, w.chat.all())
	}

	w.Gh.Set(func() { w.Gh.Workflows["ci.yml"] += docsJob })
	sv.step(time.Hour)
	if n := w.chat.count("清单有变化"); n != 1 {
		t.Fatalf("after the change %d change notices, want 1: %q", n, w.chat.all())
	}
	total := len(w.chat.all())
	sv.step(time.Hour)
	if n := len(w.chat.all()); n != total {
		t.Fatalf("the tick after the change notice sent %q", w.chat.all()[total:])
	}
	sv.stop()

	w.restart()
	sv = serve(t, w.App, w.Cfg, w.Clk, time.Hour, nil)
	<-sv.ticks
	sv.step(time.Hour)
	sv.step(time.Hour)
	if n := len(w.chat.all()); n != total {
		t.Fatalf("after a restart the kit sent %q again", w.chat.all()[total:])
	}
	if !w.App.Onboard.Served("p") {
		t.Error("the onboarded project is not served after the restart with gaps")
	}
	sv.stop()
}

// Failures of the read (server error, rate limit, no directory, unparseable
// file) never fail a tick, never stop the project and tell the owner at most
// once; recovery is silent.
func TestCiKitDaemonFailureModesNeverSpam(t *testing.T) {
	t.Parallel()
	w := newCIWorld(t, noSeed)
	sv := serve(t, w.App, w.Cfg, w.Clk, time.Hour, nil) // a tick error fails the test (serve)
	<-sv.ticks
	if n := len(w.chat.all()); n != 1 {
		t.Fatalf("first tick sent %d messages, want the one reminder", n)
	}
	base := w.chat.all()

	for _, status := range []int{500, 403} {
		w.Gh.Set(func() { w.Gh.WorkflowFail = status })
		reads := w.reads()
		sv.step(time.Hour)
		sv.step(time.Hour)
		if w.reads() == reads {
			t.Errorf("status %d: the kit did not try to read", status)
		}
		if got := w.chat.all(); len(got) != len(base) {
			t.Fatalf("status %d: read failure told the owner %q", status, got[len(base):])
		}
	}
	w.Gh.Set(func() { w.Gh.WorkflowFail = 0 })
	sv.step(time.Hour)
	if got := w.chat.all(); len(got) != len(base) {
		t.Fatalf("recovery told the owner %q", got[len(base):])
	}

	w.Gh.Set(func() { w.Gh.Workflows["bad.yml"] = brokenYAML })
	sv.step(time.Hour)
	if n := w.chat.count("读不懂"); n != 1 {
		t.Fatalf("parse error told %d times, want 1: %q", n, w.chat.all())
	}
	sv.step(time.Hour)
	sv.step(time.Hour)
	if n := w.chat.count("读不懂"); n != 1 {
		t.Fatalf("parse error repeated: %d times", n)
	}
	w.Gh.Set(func() { delete(w.Gh.Workflows, "bad.yml") })
	sv.step(time.Hour)
	if n := len(w.chat.all()); n != len(base)+1 {
		t.Fatalf("fixing the file told the owner %q", w.chat.all()[len(base)+1:])
	}

	// No workflow directory (404) is an empty repository: told as a change
	// once, never as an error.
	w.Gh.Set(func() { w.Gh.WorkflowFail = 404 })
	sv.step(time.Hour)
	sv.step(time.Hour)
	if n := w.chat.count("清单有变化"); n > 1 {
		t.Fatalf("404 told %d change notices", n)
	}
	if !w.App.Onboard.Served("p") {
		t.Error("a failing read stopped the project")
	}
	sv.stop()
}

// A requirement goes to done while every read of the workflow files fails.
func TestCiKitDaemonReadFailureDoesNotBlockRequirement(t *testing.T) {
	t.Parallel()
	w := newCIWorld(t, Seed)
	w.Gh.Set(func() { w.Gh.WorkflowFail = 500 })
	sv := serve(t, w.App, w.Cfg, w.Clk, app.DefaultTick, w.App.Sched.WaitSessions)
	<-sv.ticks
	for i := 0; i < 200 && !w.AllDone(); i++ {
		sv.step(app.DefaultTick)
	}
	if !w.AllDone() {
		t.Fatalf("requirement not done with the workflow read failing\n%s", sv.out.String())
	}
	if got := w.chat.all(); len(got) != 0 {
		t.Errorf("a failing read told the owner %q", got)
	}
	if w.reads() < 2 {
		t.Errorf("only %d workflow reads happened, the kit did not retry", w.reads())
	}
	sv.stop()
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
	w := newCIWorld(t, noSeed)
	w.Gh.Set(func() { w.Gh.Workflows = map[string]string{"ci.yml": wf.String()} })
	sv := serve(t, w.App, w.Cfg, w.Clk, time.Hour, nil)
	<-sv.ticks
	got := w.chat.all()
	if len(got) != 1 {
		t.Fatalf("first tick sent %d messages, want one reminder", len(got))
	}
	if n := len([]rune(got[0])); n > 1500 || !strings.Contains(got[0], "还有 ") || !strings.Contains(got[0], "foreman onboard p") {
		t.Fatalf("reminder of %d chars lacks the tail or the command: %q", n, got[0])
	}
	sv.stop()

	w2 := newCIWorld(t, noSeed)
	w2.chat.fail = true
	w2.Gh.Set(func() { w2.Gh.Workflows = map[string]string{"ci.yml": wf.String()} })
	sv = serve(t, w2.App, w2.Cfg, w2.Clk, time.Hour, nil)
	<-sv.ticks
	first := w2.chat.attempts()
	if first != 1 {
		t.Fatalf("first tick tried %d sends, want 1", first)
	}
	for i := 0; i < 5; i++ {
		sv.step(time.Hour)
	}
	if n := w2.chat.attempts(); n != first {
		t.Fatalf("a refused reminder was retried: %d attempts after 5 more ticks", n)
	}
	sv.step(24 * time.Hour)
	if n := w2.chat.attempts(); n != first+1 {
		t.Fatalf("a day later %d attempts, want %d", n, first+1)
	}
	sv.stop()
}
