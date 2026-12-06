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
	"github.com/andrewrong/foreman/internal/harness/scripted"
)

// TestBlueprintCheckFindingsReachCoder: a blueprint requirement whose check is
// refused by the privacy gate gets the reason written as a check finding, and the
// repair coder's context.md shows it (D-242): the gate, the file and line, the
// rule name and how to fix it. Before D-242 add_findings:check was in the table
// but no code ran it, so the repair coder was sent back blind and, changing
// nothing, handed the same failure in again (R-optdesk-76).
func TestBlueprintCheckFindingsReachCoder(t *testing.T) {
	t.Parallel()
	// Built at run time: the gate would refuse this file if the digest were written out.
	digest := strings.Join([]string{"gh", "p_", "R7kQ2mX9vL4tP8wZ", "3bN6cD1fG5hJ0sA2", "yU9a"}, "")
	q := NewScriptQueue(t)
	q.Push(api.RoleCoder, CoderCommits("implement Sum", map[string]string{
		"sum.go": SumGo, "sum_test.go": SumTst,
		"rules.txt": "token: " + digest + "\n",
	}))
	fix := CoderCommits("drop the digest", map[string]string{"sum.go": SumGo})
	// The gate scans every commit of the step, so the fix rewrites the single
	// commit instead of adding a deletion on top of it.
	fix.Actions = append([]scripted.Action{{Git: []string{"reset", "-q", "--soft", "HEAD~1"}}, {Git: []string{"rm", "-q", "-f", "rules.txt"}}}, fix.Actions...)
	fix.NeedFresh = true // every repair round starts a new session (D-301)
	q.Push(api.RoleCoder, fix)
	f, a, clk, _ := worldWith(t, q, 0)
	insertBlueprintReq(t, a)
	// Runs' directories are removed once their results are committed (D-086), so
	// context.md is copied out after every tick.
	contexts := map[string]string{}
	var st string
	for tick := 1; tick <= 200 && st != "done"; tick++ {
		clk.Advance(5 * time.Second)
		if _, err := a.Sched.Tick(context.Background()); err != nil {
			t.Fatalf("tick %d: %v", tick, err)
		}
		a.Sched.WaitSessions()
		ms, _ := filepath.Glob(filepath.Join(f.Home, "runs", "*", "context.md"))
		for _, m := range ms {
			if b, err := os.ReadFile(m); err == nil {
				contexts[filepath.Base(filepath.Dir(m))] = string(b)
			}
		}
		Query(t, a, `SELECT COALESCE(json_extract(bp, '$.state'), 'drafted') FROM requirements WHERE id = 'R-m1'`, &st)
	}
	if st != "done" {
		t.Fatalf("blueprint state %q, want done", st)
	}

	var n int
	var problem, tail, status string
	Query(t, a, `SELECT count(*) FROM findings WHERE req_id = 'R-m1' AND kind = 'check'`, &n)
	if n != 1 {
		t.Fatalf("%d check findings for R-m1, want 1", n)
	}
	Query(t, a, `SELECT problem, log_tail, status FROM findings WHERE req_id = 'R-m1' AND kind = 'check'`, &problem, &tail, &status)
	if !strings.Contains(problem, "privguard") {
		t.Errorf("finding problem %q does not name the gate", problem)
	}
	for _, want := range []string{"rules.txt@", "github-pat", "Every commit is scanned on its own", "amend or squash", "force-push"} {
		if !strings.Contains(tail, want) {
			t.Errorf("finding log tail lacks %q:\n%s", want, tail)
		}
	}
	if strings.Contains(tail, digest[:16]) {
		t.Errorf("finding log tail holds the matched digest:\n%s", tail)
	}
	if status != "closed" {
		t.Errorf("finding status %s after the repaired check passed, want closed", status)
	}

	var second string
	Query(t, a, `SELECT id FROM runs WHERE req_id = 'R-m1' AND role = 'coder' ORDER BY length(id) DESC, id DESC LIMIT 1`, &second)
	prev := Sections(contexts[second])["Previous failure"]
	for _, want := range []string{"privguard", "rules.txt@", "github-pat", "amend or squash"} {
		if !strings.Contains(prev, want) {
			t.Errorf("repair coder's Previous failure lacks %q:\n%s", want, prev)
		}
	}
}
