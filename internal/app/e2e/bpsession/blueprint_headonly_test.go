package bpsession

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/app"
	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/config/schema"
	"github.com/andrewrong/foreman/internal/harness/api"
	"github.com/andrewrong/foreman/internal/harness/scripted"
	"github.com/andrewrong/foreman/internal/pipeline/state"

	. "github.com/andrewrong/foreman/internal/app/e2e/kit"
)

// mixedCommit is a coder that commits test and code together, with the trailer
// old coder prompts asked for.
func mixedCommit(msg string, files map[string]string) scripted.Script {
	var acts []scripted.Action
	for path, body := range files {
		acts = append(acts, scripted.Action{Write: &scripted.Write{Path: path, Content: body}})
	}
	return scripted.Script{Actions: append(acts,
		scripted.Action{Git: []string{"add", "-A"}},
		scripted.Action{Git: []string{"commit", "-q", "-m", msg, "-m", "No-Red: written as one unit"}},
		scripted.Action{Write: &scripted.Write{Path: "$RUN_DIR/result.json", Content: CoderOkResult}},
		scripted.Action{Finish: &scripted.Finish{Turns: 2, Input: 100, Output: 20, Text: "done"}})}
}

func noRedGreenText(t *testing.T, what, text string) {
	t.Helper()
	for _, bad := range []string{"red-green", "Red-green", "No-Red", "先红"} {
		if strings.Contains(text, bad) {
			t.Errorf("%s still carries %q:\n%s", what, bad, text)
		}
	}
}

// test:blueprint-check-judges-head-only (D-674): the check runs the final head
// only. Test and code committed together pass, nothing replays the history, the
// reviewer gets no verdict about it, and the pull request table claims no red run.
func TestBlueprintCheckJudgesHeadOnly(t *testing.T) {
	t.Parallel()
	q := NewScriptQueue(t)
	q.Push(api.RoleCoder, mixedCommit("Sum with its test", map[string]string{"sum.go": SumGo, "sum_test.go": SumTst}))
	q.Push(api.RoleReviewer, ReviewerSays("approve", "sum.go", 3))
	f, a, clk, gh := FlowWorldGh(t, q)
	SubmitUnflowed(t, a)
	contexts := map[string]string{}
	DriveBlueprint(t, a, clk, 300, "done", CollectContexts(f, contexts))

	if n, _ := CoderRuns(t, a); n != 1 {
		t.Errorf("coder runs = %d, want 1", n)
	}
	noRedGreenText(t, "reviewer context", contexts[NthRun(t, a, api.RoleReviewer, 0)])
	var note, times string
	Query(t, a, `SELECT COALESCE(note, ''), COALESCE(cmd_times, '') FROM runs WHERE role = 'check'`, &note, &times)
	noRedGreenText(t, "check run note", note)
	if strings.Contains(times, `"p":"replay"`) || !strings.Contains(times, `"p":"l0"`) {
		t.Errorf("check commands = %s; want L0 and no replay", times)
	}
	var bodies string
	gh.Mu.Lock()
	defer gh.Mu.Unlock()
	for _, pr := range gh.Created {
		bodies += pr.Body
	}
	noRedGreenText(t, "pull request body", bodies)
	if !strings.Contains(bodies, "| A1 | When Sum(1,2) is called the system shall return 3 | TestSum |") {
		t.Errorf("pull request body has no coverage table for A1/TestSum: %q", bodies)
	}
}

// test:blueprint-upgrade-resumes-red-green-records (D-674): a requirement whose
// check run was written by the replaying release (red-green lines in the note,
// replay commands in cmd_times, No-Red trailers in the history) goes on after
// the upgrade through review, repair and another check to done, and the old
// records stay as they were.
func TestBlueprintUpgradeResumesRedGreenRecords(t *testing.T) {
	t.Parallel()
	q := NewScriptQueue(t)
	q.Push(api.RoleCoder, mixedCommit("Sum with its test", map[string]string{"sum.go": SumGo, "sum_test.go": SumTst}))
	q.Push(api.RoleReviewer, ReviewerSays("changes", "sum.go", 3, "Sum lacks a doc comment"))
	q.Push(api.RoleCoder, mixedCommit("Document Sum", map[string]string{"sum.go": "// Sum adds two ints.\n" + SumGo}))
	q.Push(api.RoleReviewer, ReviewerSays("approve", "sum.go", 3))

	f := NewFixture(t)
	clk := clock.NewFake(time.Unix(1_800_000_000, 0))
	_, ghURL := NewFakeGitHub(t, func(branch string) string { return f.RemoteSHA("refs/heads/" + branch) })
	cfg := f.Config(clk, ghURL, func(string, state.Event, state.Outcome) {})
	cfg.ScriptFor, cfg.SessionMaxTurns = q.Pick, 50
	cfg.Pipeline = &schema.Pipeline{DefaultFlow: "blueprint", SessionResume: true}
	a, err := app.Compose(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.Close() })
	SubmitUnflowed(t, a)
	contexts := map[string]string{}
	DriveBlueprint(t, a, clk, 300, "reviewing", CollectContexts(f, contexts))

	const oldNote = "red-green not proven: commit abc1234 (Sum with its test) adds tests (TestSum) together with non-test files (sum.go)\nNo-Red (the coder's reason why red was not possible): written as one unit"
	const oldTimes = `{"cmds":[{"p":"replay","k":"test","l":"go test -run TestSum","s":0,"d":9000,"c":31000,"x":1}]}`
	SqlExec(t, a, `UPDATE runs SET note = ?, cmd_times = ? WHERE role = 'check'`, oldNote, oldTimes)
	var old string
	Query(t, a, `SELECT id FROM runs WHERE role = 'check'`, &old)
	a = Restart(t, a, &cfg, "upgraded")

	DriveBlueprint(t, a, clk, 300, "checking", CollectContexts(f, contexts))
	a = Restart(t, a, &cfg, "upgraded-again") // and once more with the repair's check pending
	DriveBlueprint(t, a, clk, 300, "done", CollectContexts(f, contexts))

	if n, st := CoderRuns(t, a); n != 2 {
		t.Errorf("coder runs = %d (%s), want the first and one repair", n, st)
	}
	for n := range 2 {
		id := NthRun(t, a, api.RoleReviewer, n)
		if contexts[id] == "" {
			t.Fatalf("no context of reviewer run %d", n)
		}
		noRedGreenText(t, "reviewer context", contexts[id])
	}
	var note, times string
	Query(t, a, `SELECT note, cmd_times FROM runs WHERE id = '`+old+`'`, &note, &times)
	if note != oldNote || times != oldTimes {
		t.Errorf("old records changed: note %q, cmd_times %q", note, times)
	}
}
