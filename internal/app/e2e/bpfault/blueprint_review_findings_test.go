package bpfault

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	. "github.com/andrewrong/foreman/internal/app/e2e/kit"
	"github.com/andrewrong/foreman/internal/harness/api"
)

// TestBlueprintReviewFindingsReachCoder: the items of a review_changes verdict
// are written as review findings and the repair coder's context.md lists them
// (D-244). Before D-244 the blueprint flow ignored the add_findings effect, so a
// requirement was sent back to the coder with no items and handed off with the
// same complaint twice (R-optdesk-76). The findings close once a review passes.
// Both the first review and the re-review after the repair list the
// requirement's Change (D-632).
func TestBlueprintReviewFindingsReachCoder(t *testing.T) {
	t.Parallel()
	q := NewScriptQueue(t)
	q.Push(api.RoleCoder, CoderCommits("implement Sum", map[string]string{"sum.go": SumGo, "sum_test.go": SumTst}))
	q.Push(api.RoleReviewer, ReviewerSays("changes", "sum.go", 3, "Sum overflows on large inputs", "Sum lacks a doc comment"))
	fix := CoderCommits("handle overflow", map[string]string{"sum.go": SumGo + "\n// Sum adds.\n"})
	fix.NeedFresh = true // every repair round starts a new session (D-301)
	q.Push(api.RoleCoder, fix)
	q.Push(api.RoleReviewer, ReviewerSays("approve", "sum.go", 3))
	f, a, clk, _ := WorldWith(t, q, 0)
	InsertBlueprintReq(t, a)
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
	Query(t, a, `SELECT count(*) FROM findings WHERE req_id = 'R-m1' AND kind = 'review'`, &n)
	if n != 2 {
		t.Fatalf("%d review findings for R-m1, want 2", n)
	}
	Query(t, a, `SELECT count(*) FROM findings WHERE req_id = 'R-m1' AND kind = 'review' AND status = 'open'`, &n)
	if n != 0 {
		t.Errorf("%d review findings still open after the approving review, want 0", n)
	}

	var reviews int
	for id, c := range contexts {
		if !strings.Contains(c, "(reviewer)") {
			continue
		}
		reviews++
		if !strings.Contains(c, "Change:\n- sum.go\n") {
			t.Errorf("reviewer context of %s lacks the change list:\n%s", id, c)
		}
	}
	if reviews != 2 {
		t.Errorf("%d reviewer contexts, want the first review and the re-review", reviews)
	}

	var second string
	Query(t, a, `SELECT id FROM runs WHERE req_id = 'R-m1' AND role = 'coder' ORDER BY length(id) DESC, id DESC LIMIT 1`, &second)
	md := contexts[second]
	for _, want := range []string{"Sum overflows on large inputs", "Sum lacks a doc comment", "sum.go"} {
		if !strings.Contains(md, want) {
			t.Errorf("repair coder's context lacks %q:\n%s", want, md)
		}
	}
}
