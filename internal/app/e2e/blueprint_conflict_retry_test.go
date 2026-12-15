package e2e

import (
	"context"
	"strings"
	"testing"

	. "github.com/andrewrong/foreman/internal/app/e2e/kit"
	"github.com/andrewrong/foreman/internal/harness/api"
)

// TestBlueprintConflictRetryReachesCoder (D-298): the check hits a real content
// conflict with the default branch on the last repair round and hands off; the
// owner's continue used to go straight back to checking on the unchanged head,
// which hit the same conflict and handed off again (R-optdesk-101). It now runs
// a coder whose Previous failure is the conflict text and the files, and no
// check runs on the way.
func TestBlueprintConflictRetryReachesCoder(t *testing.T) {
	t.Parallel()
	q := NewScriptQueue(t)
	q.Push(api.RoleCoder, CoderCommits("implement Sum", OkFiles()))
	retry := CoderCommits("merge main and resolve", map[string]string{"resolved.txt": "ok\n"})
	retry.NeedFresh = true // every repair round starts a new session (D-301)
	q.Push(api.RoleCoder, retry)
	f, a, clk, _ := WorldWith(t, q, 0)
	InsertBlueprintReq(t, a)
	contexts := map[string]string{}
	pushed := false
	conflict := func() {
		if pushed || BpField(t, a, "$.state") != "checking" {
			return
		}
		pushed = true
		// main changes the same file the coder wrote, and this is the last repair round
		f.PushMain(map[string]string{"sum.go": "package sum\n\n// rewritten on main\nfunc Sum(a, b int) int { return b + a }\n"}, "rewrite sum on main")
		SqlExec(t, a, `UPDATE requirements SET bp = json_set(bp, '$.repair_rounds', 2) WHERE id = 'R-m1'`)
	}
	DriveBlueprint(t, a, clk, 60, "handed_off", conflict, CollectContexts(f, contexts))
	if !pushed {
		t.Fatal("the conflict was never pushed")
	}
	if got := BpField(t, a, "$.handoff_conflict"); got != "1" {
		t.Fatalf("handoff_conflict %q after the conflict hand-off, want 1; bp state %s", got, BpField(t, a, "$.state"))
	}

	msg, err := a.Resume(context.Background(), "R-m1", "")
	if err != nil {
		t.Fatalf("continue: %v", err)
	}
	if strings.Contains(msg, "checking") {
		t.Errorf("continue message %q says it went back to checking", msg)
	}
	if got := BpField(t, a, "$.state"); got == "checking" || got == "handed_off" {
		t.Fatalf("state %q after continue, want queued", got)
	}
	if got := BpField(t, a, "$.next_session"); got != "repair" {
		t.Errorf("next_session %q, want repair", got)
	}
	if got := BpField(t, a, "$.repair_rounds"); got != "1" {
		t.Errorf("repair_rounds %q, want a fresh round (1)", got)
	}

	DriveBlueprint(t, a, clk, 40, "checking", CollectContexts(f, contexts))
	var coders int
	Query(t, a, `SELECT count(*) FROM runs WHERE req_id = 'R-m1' AND role = 'coder'`, &coders)
	if coders != 2 {
		t.Fatalf("%d coder runs, want 2 (the retry ran a coder)", coders)
	}
	var last string
	Query(t, a, `SELECT id FROM runs WHERE req_id = 'R-m1' AND role = 'coder' ORDER BY length(id) DESC, id DESC LIMIT 1`, &last)
	failure := Sections(contexts[last])["Previous failure"]
	for _, want := range []string{"Real content conflict with the default branch", "git merge refs/foreman/default", "sum.go"} {
		if !strings.Contains(failure, want) {
			t.Errorf("retry coder's Previous failure lacks %q:\n%s", want, contexts[last])
		}
	}
}
