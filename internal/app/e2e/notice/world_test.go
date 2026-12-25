package notice

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/app"
	. "github.com/andrewrong/foreman/internal/app/e2e/kit"
	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/harness/api"
	"github.com/andrewrong/foreman/internal/harness/scripted"
	"github.com/andrewrong/foreman/internal/pipeline/state"
	"github.com/andrewrong/foreman/internal/spec/model"
)

// sqlExec runs one write statement against the work database.
func sqlExec(t *testing.T, a *app.App, q string) {
	t.Helper()
	err := a.Stores.Work.Write(context.Background(), func(tx *sql.Tx) error { _, err := tx.Exec(q); return err })
	if err != nil {
		t.Fatalf("%s: %v", q, err)
	}
}

// retryWorldFull is a blueprint requirement that the privacy gate refuses twice
// with the same signature (it is handed off); step ticks the daemon until the
// blueprint reaches a state. It is the loop package's copy of the e2e fixture.
func retryWorldFull(t *testing.T) (a *app.App, contexts map[string]string, step func(until string, max int), clk *clock.Fake, cfg app.Config) {
	digest := "gh" + "p_" + "R7kQ2mX9vL4tP8wZ3bN6cD1fG5hJ0sA2yU9a" // built at run time: the gate would refuse the file otherwise
	q := NewScriptQueue(t)
	q.Push(api.RoleCoder, CoderCommits("implement Sum", map[string]string{
		"sum.go": SumGo, "sum_test.go": SumTst,
		"rules.txt": "token: " + digest + "\n",
	}))
	same := CoderCommits("tidy", map[string]string{"notes.txt": "tidy\n"})
	same.NeedFresh = true // every repair round starts a new session (D-301)
	q.Push(api.RoleCoder, same)
	fix := CoderCommits("drop the digest", map[string]string{"sum.go": SumGo, "notes.txt": "tidy\n"})
	fix.Actions = append([]scripted.Action{{Git: []string{"reset", "-q", "--soft", "HEAD~2"}}, {Git: []string{"rm", "-q", "-f", "rules.txt"}}}, fix.Actions...)
	fix.NeedFresh = true
	q.Push(api.RoleCoder, fix)
	f, a, clk, cfg := worldWith(t, q, 0)
	req := model.Requirement{ID: ReqID, Kind: model.KindFeature, Source: model.SourceOwner, Priority: model.P2, Flow: model.FlowBlueprint,
		SpecVersion: 1, Branch: "foreman/" + ReqID, Hold: model.HoldNone, Status: model.StatusSubmitted, Size: model.SizeS,
		Spec: model.Spec{Title: "add Sum", Goal: "Sum adds two ints", Change: []string{"sum.go"},
			Outcome: []model.Acceptance{{ID: "A1", EARS: "When Sum(1,2) is called the system shall return 3",
				Verify: model.VerifyTest, VerifyDetail: "go test ./...", SandboxOK: true}}}}
	if err := state.InsertRequirement(context.Background(), a.Stores.Work, req); err != nil {
		t.Fatal(err)
	}
	contexts = map[string]string{}
	step = func(until string, max int) {
		t.Helper()
		var st string
		for tick := 1; tick <= max && st != until; tick++ {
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
		if st != until {
			t.Fatalf("blueprint state %q, want %s", st, until)
		}
	}
	return a, contexts, step, clk, cfg
}

// bpField is the JSON path of R-m1's blueprint machine as text.
func bpField(t *testing.T, a *app.App, path string) (v string) {
	t.Helper()
	Query(t, a, `SELECT COALESCE(CAST(json_extract(bp, '`+path+`') AS TEXT), '') FROM requirements WHERE id = 'R-m1'`, &v)
	return v
}

// worldWith composes the app over a fixture and a fake GitHub, with the
// scripts of q and maxTurns turns per session.
func worldWith(t *testing.T, q *ScriptQueue, maxTurns int) (*Fixture, *app.App, *clock.Fake, app.Config) {
	f := NewFixture(t)
	clk := clock.NewFake(time.Unix(1_800_000_000, 0))
	_, ghURL := NewFakeGitHub(t, func(branch string) string { return f.RemoteSHA("refs/heads/" + branch) })
	cfg := f.Config(clk, ghURL, func(string, state.Event, state.Outcome) {})
	cfg.ScriptFor, cfg.SessionMaxTurns = q.Pick, maxTurns
	a, err := app.Compose(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.Close() })
	return f, a, clk, cfg
}
