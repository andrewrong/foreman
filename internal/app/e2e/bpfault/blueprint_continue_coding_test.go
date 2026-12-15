package bpfault

import (
	"context"
	"strings"
	"testing"

	. "github.com/andrewrong/foreman/internal/app/e2e/kit"
	"github.com/andrewrong/foreman/internal/harness/api"
)

// TestBlueprintContinueAfterCoderHandoffRunsCoder (D-291): a requirement handed
// off in coding (the coder reported a foreman defect, R-optdesk-81) went back to
// checking on `foreman continue`, re-ran the check on the unchanged branch and
// handed off again. It now goes back to coding: a fresh coder run whose brief
// has the acceptance list with verify (D-288) and the reason the previous
// session stopped, and the CLI message says where it resumed. A stale open
// review finding stays in the brief; a check that would fail is not run first.
func TestBlueprintContinueAfterCoderHandoffRunsCoder(t *testing.T) {
	t.Parallel()
	q := NewScriptQueue(t)
	q.Push(api.RoleCoder, DefectScript("coder", ""))
	retry := CoderCommits("implement Sum", OkFiles())
	retry.NeedResume = true // the new run resumes the session that stopped
	q.Push(api.RoleCoder, retry)
	f, a, clk, _ := WorldWith(t, q, 0)
	InsertBlueprintReq(t, a)
	contexts := map[string]string{}
	DriveBlueprint(t, a, clk, 40, "handed_off", CollectContexts(f, contexts))

	var coders int
	Query(t, a, `SELECT count(*) FROM runs WHERE req_id = 'R-m1' AND role = 'coder'`, &coders)
	msg, err := a.Resume(context.Background(), "R-m1", "")
	if err != nil {
		t.Fatalf("continue: %v", err)
	}
	for _, want := range []string{"coding", "coder"} {
		if !strings.Contains(msg, want) {
			t.Errorf("continue message %q does not say it resumed in %s", msg, want)
		}
	}
	if strings.Contains(msg, "checking") {
		t.Errorf("continue message %q still says checking", msg)
	}
	if got := BpField(t, a, "$.state"); got == "checking" || got == "handed_off" {
		t.Fatalf("state %q after continue, want coding or queued", got)
	}

	DriveBlueprint(t, a, clk, 120, "done", CollectContexts(f, contexts))
	var now int
	Query(t, a, `SELECT count(*) FROM runs WHERE req_id = 'R-m1' AND role = 'coder'`, &now)
	if now != coders+1 {
		t.Fatalf("%d coder runs after continue, want %d", now, coders+1)
	}
	var last string
	Query(t, a, `SELECT id FROM runs WHERE req_id = 'R-m1' AND role = 'coder' ORDER BY length(id) DESC, id DESC LIMIT 1`, &last)
	md := contexts[last]
	secs := Sections(md)
	if prev := secs["Previous failure"]; !strings.Contains(prev, DefectReason) {
		t.Errorf("new coder's Previous failure lacks the session's reason %q:\n%s", DefectReason, md)
	}
	step := ""
	for title, body := range secs {
		if strings.HasPrefix(title, "Current step") {
			step = body
		}
	}
	for _, want := range []string{"A1", "Sum(1,2)", "go test ./..."} {
		if !strings.Contains(step, want) {
			t.Errorf("new coder's acceptance list lacks %q:\n%s", want, step)
		}
	}
}
