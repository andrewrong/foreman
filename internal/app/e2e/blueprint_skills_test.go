package e2e

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	. "github.com/andrewrong/foreman/internal/app/e2e/kit"
	"github.com/andrewrong/foreman/internal/harness/api"
	"github.com/andrewrong/foreman/prompts"
)

// TestBlueprintRunsCarrySkills: in a real blueprint run every session's run
// directory holds the skill bodies skills.yaml assigns its role, so the claude
// adapter injects them into the prompt (D-245). A feature coder gets none; the
// reviewer gets codebase-design and code-review.
func TestBlueprintRunsCarrySkills(t *testing.T) {
	t.Parallel()
	q := NewScriptQueue(t)
	q.Push(api.RoleCoder, CoderCommits("implement Sum", map[string]string{"sum.go": SumGo, "sum_test.go": SumTst}))
	f, a, clk, _ := worldWith(t, q, 0)
	insertBlueprintReq(t, a)
	// Run directories are removed once results are committed (D-086): copy the
	// skills out after every tick.
	skills := map[string]map[string]string{}
	var st string
	for tick := 1; tick <= 200 && st != "done"; tick++ {
		clk.Advance(5 * time.Second)
		if _, err := a.Sched.Tick(context.Background()); err != nil {
			t.Fatalf("tick %d: %v", tick, err)
		}
		a.Sched.WaitSessions()
		ms, _ := filepath.Glob(filepath.Join(f.Home, "runs", "*", "skills", "*.md"))
		for _, m := range ms {
			b, err := os.ReadFile(m)
			if err != nil {
				continue
			}
			run := filepath.Base(filepath.Dir(filepath.Dir(m)))
			if skills[run] == nil {
				skills[run] = map[string]string{}
			}
			skills[run][strings.TrimSuffix(filepath.Base(m), ".md")] = string(b)
		}
		Query(t, a, `SELECT COALESCE(json_extract(bp, '$.state'), 'drafted') FROM requirements WHERE id = 'R-m1'`, &st)
	}
	if st != "done" {
		t.Fatalf("blueprint state %q, want done", st)
	}
	var coder, reviewer string
	Query(t, a, `SELECT id FROM runs WHERE req_id = 'R-m1' AND role = 'coder' ORDER BY length(id), id LIMIT 1`, &coder)
	Query(t, a, `SELECT id FROM runs WHERE req_id = 'R-m1' AND role = 'reviewer' ORDER BY length(id), id LIMIT 1`, &reviewer)
	wantCoder := map[string]string{}
	for _, sk := range prompts.SkillsFor("coder", "feature") {
		wantCoder[sk.Name] = sk.Body
	}
	if len(wantCoder) != 2 || wantCoder["tdd"] == "" || wantCoder["codebase-design"] == "" {
		t.Fatalf("registry gives the feature coder %d skills, want tdd and codebase-design", len(wantCoder))
	}
	for name, body := range wantCoder {
		if got := skills[coder][name]; got != body {
			t.Errorf("coder run %s skill %s differs from the embedded body (have %v)", coder, name, skills[coder])
		}
	}
	want := map[string]string{}
	for _, sk := range prompts.SkillsFor("reviewer", "feature") {
		want[sk.Name] = sk.Body
	}
	if len(want) != 2 {
		t.Fatalf("registry gives the reviewer %d skills, want 2", len(want))
	}
	for name, body := range want {
		if got := skills[reviewer][name]; got != body {
			t.Errorf("reviewer run %s skill %s differs from the embedded body (have %v)", reviewer, name, skills[reviewer])
		}
	}
}
