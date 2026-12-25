package notice

import (
	"context"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/andrewrong/foreman/internal/app"
	. "github.com/andrewrong/foreman/internal/app/e2e/kit"
	"github.com/andrewrong/foreman/internal/config/schema"
)

const ciFirstWorkflow = "name: CI\non:\n  pull_request:\njobs:\n  ci:\n    runs-on: ubuntu-latest\n    steps:\n      - run: make lint\n"

// test:ci-kit-first-run-daemon (D-192): the first CI run of a requirement fails
// on a check that has no local L0; the real pipeline (CILive and the
// blueprint's CI observation, the fake GitHub's check runs) tells the owner
// once, naming the check; later rounds add no second notice.
func TestCiKitFirstRunDaemon(t *testing.T) {
	t.Parallel()
	var covered atomic.Bool
	covered.Store(true)
	s := NewScenarioTuned(t, Seed, func(cfg *app.Config) {
		cfg.CILive = func(string) schema.Project {
			if !covered.Load() {
				return schema.Project{}
			}
			return schema.Project{CI: []schema.CICheck{
				{Workflow: "secrets.yml", Job: "scan", Waive: "runs only on GitHub"},
				{Workflow: "ci.yml", Job: "ci", Waive: "runs only on GitHub"},
			}}
		}
	})
	var mu sync.Mutex
	var sent []string
	s.App.SetCIKitNotify(func(_ context.Context, text string) error {
		mu.Lock()
		defer mu.Unlock()
		sent = append(sent, text)
		return nil
	}, nil)
	covered.Store(false) // the rows are gone after the project was onboarded
	s.Gh.Set(func() { s.Gh.Workflows = map[string]string{"ci.yml": ciFirstWorkflow} })

	failHead := ""
	s.Gh.Plan = func(head string, _ int) CiOutcome {
		if failHead == "" {
			failHead = head // the first head fails, later heads pass
		}
		if head == failHead {
			return CiOutcome{Conclusion: "failure", Log: "=== RUN   TestSumIntegration\n--- FAIL: TestSumIntegration (0.00s)\nFAIL\n"}
		}
		return CiOutcome{Conclusion: "success"}
	}
	s.Q.Push("coder", CoderCommits("implement Sum", OkFiles()))
	s.Q.Push("coder", CoderCommits("repair CI", map[string]string{"notes.txt": "ci repaired\n"}))
	s.UntilTolerant(300, "settled", func() bool { return slices.Contains([]string{"done", "handed_off"}, s.Bp()) })
	mu.Lock()
	defer mu.Unlock()
	n := 0
	for _, m := range sent {
		if strings.Contains(m, "首轮 CI 失败") {
			n++
			if !strings.Contains(m, "没有本地 L0") || !strings.Contains(m, "ci") || !strings.Contains(m, ReqID) {
				t.Errorf("first-run notice does not name the check and the requirement: %q", m)
			}
		}
	}
	if n != 1 {
		t.Fatalf("first-run notices = %d, want 1; all messages: %q", n, sent)
	}
}
