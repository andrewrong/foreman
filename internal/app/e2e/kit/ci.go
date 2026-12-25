package kit

import (
	"context"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/andrewrong/foreman/internal/app"
	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/config/schema"
)

// CIWorkflow is a workflow with one job, and WorkflowsGet the request that
// lists the project's workflow files.
const (
	CIWorkflow   = "name: CI\non:\n  pull_request:\njobs:\n  ci:\n    runs-on: ubuntu-latest\n    steps:\n      - run: make lint\n"
	WorkflowsGet = "GET /repos/acme/widgets/contents/.github/workflows"
)

// NoSeed is the seed of a world with nothing to do.
func NoSeed(*testing.T, *app.App, clock.Clock) {}

// CIChat records what the CI kit sends to the owner.
type CIChat struct {
	mu    sync.Mutex
	sent  []string
	Fail  bool // refuse every send like Telegram's "message is too long"
	tries int
}

func (c *CIChat) Send(_ context.Context, text string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.tries++
	if c.Fail {
		return errors.New("bad request, Bad Request: message is too long")
	}
	c.sent = append(c.sent, text)
	return nil
}

func (c *CIChat) Attempts() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.tries
}

func (c *CIChat) All() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]string(nil), c.sent...)
}

func (c *CIChat) Count(sub string) int {
	n := 0
	for _, s := range c.All() {
		if strings.Contains(s, sub) {
			n++
		}
	}
	return n
}

// CIWorld is one project whose [[ci]] rows the test controls: covered (every
// check of the fake repository has a waive row) when the daemon is composed, so
// the project is onboarded (OB-19), then uncovered so gaps exist.
type CIWorld struct {
	*Scenario
	Covered atomic.Bool
	Chat    *CIChat
}

func NewCIWorld(t *testing.T, seed func(*testing.T, *app.App, clock.Clock)) *CIWorld {
	return NewCIWorldTuned(t, seed, nil)
}

// NewCIWorldTuned is NewCIWorld with a last change to the daemon's config.
func NewCIWorldTuned(t *testing.T, seed func(*testing.T, *app.App, clock.Clock), tune func(*app.Config)) *CIWorld {
	t.Helper()
	w := &CIWorld{Chat: &CIChat{}}
	w.Covered.Store(true)
	w.Scenario = NewScenarioTuned(t, seed, func(cfg *app.Config) {
		cfg.CILive = func(string) schema.Project {
			if !w.Covered.Load() {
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
	w.App.SetCIKitNotify(w.Chat.Send, nil)
	// The repository gains a CI workflow nobody wrote a row for.
	w.Covered.Store(false)
	w.Gh.Set(func() { w.Gh.Workflows = map[string]string{"ci.yml": CIWorkflow} })
	return w
}

// Restart is a new daemon process on the same home and the same fake GitHub.
func (w *CIWorld) Restart() {
	w.T.Helper()
	if err := w.App.Close(); err != nil {
		w.T.Fatal(err)
	}
	a, err := app.Compose(context.Background(), w.Cfg)
	if err != nil {
		w.T.Fatal(err)
	}
	w.T.Cleanup(func() { a.Close() })
	a.SetCIKitNotify(w.Chat.Send, nil)
	w.App = a
}

func (w *CIWorld) Reads() int { return w.Gh.Count(WorkflowsGet) }

// QuietBaseWorld is a fully covered project with nothing to do: no requirement,
// so no scheduler step ever asks GitHub about the default branch.
func QuietBaseWorld(t *testing.T, tune func(*app.Config)) *CIWorld {
	t.Helper()
	w := NewCIWorldTuned(t, NoSeed, tune)
	w.Covered.Store(true)
	return w
}

// Notices is the base notices among what the daemon sent the owner.
func (w *CIWorld) Notices() []string {
	var out []string
	for _, s := range w.Chat.All() {
		if strings.Contains(s, "默认分支") {
			out = append(out, s)
		}
	}
	return out
}
