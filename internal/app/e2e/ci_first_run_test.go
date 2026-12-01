package e2e

import (
	"context"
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
// integrate stage's CIObs hook, the fake GitHub's check runs) tells the owner
// once, naming the check, and the second, passing run adds nothing.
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
	s.AtStep(Step2, "waiting", "check", "fix", 80)
	s.Q.Push("coder", CoderFor("document Sum", map[string]string{"sum.go": sumDocGo}, fixFinding(s)))
	s.Finish()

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

// fixFinding is the finding id the integrate stage's L1 failure created, the
// acceptance of the fix step.
func fixFinding(s *Scenario) string {
	var acc string
	Query(s.T, s.App, `SELECT acceptance FROM steps WHERE id = '`+ReqID+`/S3'`, &acc)
	return strings.Trim(strings.Trim(acc, `[]`), `"`)
}
