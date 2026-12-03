package live

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/app"
	. "github.com/andrewrong/foreman/internal/app/e2e/kit"

	"github.com/andrewrong/foreman/internal/forge/ops"
	"github.com/andrewrong/foreman/internal/pipeline/lifecycle"
	"github.com/andrewrong/foreman/internal/pipeline/state"
	"github.com/andrewrong/foreman/internal/resource/gate"
	"github.com/andrewrong/foreman/internal/sandbox/launch"
)

const (
	// live6Budget bounds the whole test (a ceiling, never waited for).
	live6Budget = 25 * time.Minute
	// Tight session limits: a small function and its test need few turns.
	live6MaxTurns    = 20
	live6SessionTime = 8 * time.Minute
	live6Tick        = 5 * time.Second
)

// live6Watch reads what the end of the test no longer has: run directories
// are removed as results are committed (D-086), so their log tails and any
// secret in their small files are read at every tick and every Transition.
type live6Watch struct {
	sync.Mutex
	e      live5Env
	home   string
	tails  map[string]string // run dir name -> redacted tails
	leaks  []string
	events []string
}

func (w *live6Watch) scan() {
	dirs, _ := filepath.Glob(filepath.Join(w.home, "runs", "*"))
	w.Lock()
	defer w.Unlock()
	for _, d := range dirs {
		var tail strings.Builder
		for _, name := range []string{"stdout.log", "stderr.log", "result.json", "plan.json", "context.md"} {
			raw, err := os.ReadFile(filepath.Join(d, name))
			if err != nil {
				continue
			}
			if w.e.redacted(string(raw)) != string(raw) {
				w.leaks = append(w.leaks, filepath.Join(d, name))
			}
			if strings.HasSuffix(name, ".log") {
				fmt.Fprintf(&tail, "--- %s (last 1500 bytes, secrets removed)\n%s\n", name, w.e.redacted(string(raw[max(0, len(raw)-1500):])))
			}
		}
		w.tails[filepath.Base(d)] = tail.String()
	}
}

// report logs the event log, the loop output and the last tail of every
// session seen, secrets removed.
func (w *live6Watch) report(t *testing.T, loop string) {
	w.Lock()
	defer w.Unlock()
	t.Logf("event log:\n%s\nloop output:\n%s", w.e.redacted(strings.Join(w.events, "\n")), w.e.redacted(loop))
	for dir, tail := range w.tails {
		t.Logf("session %s:\n%s", dir, tail)
	}
}

// live6Draft is the owner's draft.json: size s, one small function with a
// per-run name, so a rerun never collides with an earlier merge.
func live6Draft(reqID, fn string) map[string]any {
	file := "calc/" + strings.ToLower(fn) + ".go"
	return map[string]any{"schema_version": 1, "req_id": reqID, "size": "s", "ready": true,
		"spec": map[string]any{
			"title":   "add calc." + fn,
			"goal":    "Package calc gains func " + fn + "(n int) int that returns n multiplied by 3, covered by a table-driven test.",
			"current": []any{map[string]any{"module": "calc", "path": "calc"}},
			"change":  []any{file, strings.TrimSuffix(file, ".go") + "_test.go"},
			"outcome": []any{map[string]any{"id": "A1", "ears": "当调用 " + fn + "(2) 时，系统应当返回 6",
				"verify": "test", "verify_detail": "go test ./calc/... runs Test" + fn + " with zero, positive and negative inputs", "sandbox_ok": true}},
			"boundaries": []any{"Touch only new files under calc/", "Do not change go.mod, mise.toml or anything under .github/"},
		},
		"single_step": map[string]any{
			"goal":       "add func " + fn + "(n int) int returning n*3 in " + file + " with a table-driven Test" + fn + " in the matching _test.go file",
			"acceptance": []any{"A1"}, "touches": []any{"calc"}}}
}

// TestLayer6EndToEndLive carries one size s requirement from the inbox to a merged
// pull request on a real repository (plan layer 6): the owner's draft.json in
// FOREMAN_HOME/inbox, the resident loop on the real clock, the real claude CLI
// in a real srt sandbox for the coder (sonnet) and the reviewer (opus, the
// default), L0, push, a pull request, the repository's GitHub Actions CI, and
// the squash merge. "Done" here means every step done and the pull request
// merged (the feedback report of the derived phase is not built yet).
//
// Inputs and prerequisites are those of TestLayer5CodeStageLive; the GitHub
// token needs contents and pull-request write on the test repository. It
// spends model quota (each run's cost and the total are logged) and leaves one
// merged commit on the default branch. The remote branch is deleted if the
// pipeline left it.
func TestLayer6EndToEndLive(t *testing.T) { runLive6(t, false) }

// TestLayer6PlannedLive is the same journey for a size m draft: the planner
// (opus) splits it into two build steps, DT-2 creates the integrate step, which
// is reviewed (S30) before PR, CI and merge. On top of TestLayer6EndToEndLive
// (same environment variables) it requires two or more build steps and a
// successful planner Run with usage. Estimate, not measured: six model runs, four
// opus, about 0.4 to 0.7 USD and 6 to 12 minutes. Plan rejections are logged.
func TestLayer6PlannedLive(t *testing.T) { runLive6(t, true) }

// live6Draft2 is a size m draft: two functions in their own files, the hint
// asking for one build step each.
func live6Draft2(reqID string, fns []string) map[string]any {
	var outcome, change []any
	for i, fn := range fns {
		file := "calc/" + strings.ToLower(fn) + ".go"
		change = append(change, file, strings.TrimSuffix(file, ".go")+"_test.go")
		call, want := fn+"(3)", []string{"6", "9"}[i]
		outcome = append(outcome, map[string]any{"id": fmt.Sprintf("A%d", i+1), "ears": "当调用 " + call + " 时，系统应当返回 " + want,
			"verify": "test", "verify_detail": "go test ./calc/... runs Test" + fn + " with zero, positive and negative inputs", "sandbox_ok": true})
	}
	return map[string]any{"schema_version": 1, "req_id": reqID, "size": "m", "ready": true,
		"spec": map[string]any{
			"title": "add calc." + fns[0] + " and calc." + fns[1],
			"goal": "Package calc gains two functions, each with a table-driven test: " + fns[0] + "(n int) int returns n*2 and " +
				fns[1] + "(n int) int returns n*n, each in its own file.",
			"current": []any{map[string]any{"module": "calc", "path": "calc"}}, "change": change, "outcome": outcome,
			"boundaries": []any{"Touch only new files under calc/", "Do not change go.mod, mise.toml or anything under .github/"},
			"hints":      []any{"Plan exactly one build step per function: each step adds one function and its test file, the second depends on the first"},
		}}
}

// runLive6 is the body of both layer 6 tests: a size s draft (one function) or,
// planned, a size m draft that needs the planner.
func runLive6(t *testing.T, planned bool) {
	e := live5Inputs(t)
	home := liveHome(t, "fm6")
	limit, models := live6Budget, map[string]string{"coder": "sonnet", "reviewer": "opus"}
	if planned {
		limit, models["planner"] = 2*live6Budget, "opus"
	}
	budget, cancelBudget := context.WithTimeout(context.Background(), limit) // hang-guard
	defer cancelBudget()
	var sfx [3]byte
	if _, err := rand.Read(sfx[:]); err != nil {
		t.Fatal(err)
	}
	cfg := e.config(t, home, models, live6MaxTurns, live6SessionTime)
	reqID := fmt.Sprintf("R-p-%d", cfg.Clock.Now().Unix())
	fns, branch := []string{"Triple" + hex.EncodeToString(sfx[:])}, "foreman/"+reqID
	draftOf := func() map[string]any { return live6Draft(reqID, fns[0]) }
	if planned {
		fns = []string{"Twice" + hex.EncodeToString(sfx[:]), "Square" + hex.EncodeToString(sfx[:])}
		draftOf = func() map[string]any { return live6Draft2(reqID, fns) }
	}
	w := &live6Watch{e: e, home: home, tails: map[string]string{}}
	cfg.Logf = func(format string, args ...any) { // the planner's rejection reasons are only here: the run directory is removed
		w.Lock()
		defer w.Unlock()
		w.events = append(w.events, cfg.Clock.Now().UTC().Format("15:04:05")+" log: "+fmt.Sprintf(format, args...))
	}
	cfg.OnTransition = func(stepID string, ev state.Event, out state.Outcome) {
		w.scan() // the Transition comes before the run directory is removed
		w.Lock()
		defer w.Unlock()
		w.events = append(w.events, fmt.Sprintf("%s %s %s -> %s/%s %s", cfg.Clock.Now().UTC().Format("15:04:05"), stepID, ev.Name, out.To.State, out.To.Stage, out.To.Reason))
	}
	fa, err := app.Compose(budget, cfg)
	if err != nil {
		t.Fatalf("compose: %s", e.redacted(err.Error()))
	}
	t.Cleanup(func() { fa.Close() })
	// The pipeline deletes the branch after the merge (D-094); this only keeps
	// the repository clean when it did not (assertLive6 fails the test then).
	t.Cleanup(func() {
		ctx := context.Background()
		if err := fa.Mirror.Update(ctx); err != nil {
			t.Errorf("cleanup: mirror update: %s (delete %s by hand if it exists)", e.redacted(err.Error()), branch)
		} else if _, err := fa.Mirror.BranchSHA(ctx, branch); err != nil {
			return // gone: nothing to delete
		}
		if err := fa.Ops.RefDelete(ctx, ops.Call{Priority: gate.P2, Caller: gate.Caller{Project: "p", Stage: "layer6-cleanup"}}, cfg.Repo, branch); err != nil {
			t.Errorf("cleanup: delete remote branch %s by hand: %v", branch, err)
		}
	})
	base, err := fa.Mirror.DefaultBranch(budget)
	if err != nil {
		t.Fatal(err)
	}
	baseSHA, err := fa.Mirror.BranchSHA(budget, base)
	if err != nil {
		t.Fatal(err)
	}

	// The owner's submit: one file in the inbox.
	draft, err := json.MarshalIndent(draftOf(), "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	draftName := reqID + ".json"
	if err := os.WriteFile(filepath.Join(lifecycle.InboxDir(home), draftName), draft, 0o600); err != nil {
		t.Fatal(err)
	}

	// The resident loop on the real clock, until the requirement is done or
	// has stopped in a way only the owner can end.
	serveCtx, stop := context.WithCancel(budget)
	defer stop()
	var verdict struct {
		sync.Mutex
		ok  bool
		why string
	}
	loopOut := &SyncBuf{}
	finished := make(chan error, 1)
	go func() {
		finished <- fa.Serve(serveCtx, cfg, app.LoopOptions{Tick: live6Tick, Out: loopOut, OnTick: func(bool, error) {
			w.scan()
			ok, why := live6Progress(fa, planned)
			verdict.Lock()
			verdict.ok, verdict.why = ok, why
			verdict.Unlock()
			if ok || why != "" {
				stop()
			}
		}})
	}()
	serveErr := <-finished
	verdict.Lock()
	ok, why := verdict.ok, verdict.why
	verdict.Unlock()
	if !ok {
		dirs, _ := filepath.Glob(filepath.Join(home, "runs", "*"))
		for _, d := range dirs {
			_, _ = launch.KillRun(d)
		}
		w.report(t, loopOut.String())
		t.Fatalf("requirement %s did not reach done (%s; budget %v, serve %v)", reqID, why, budget.Err(), serveErr)
	}
	w.report(t, loopOut.String()) // short enough to keep on success
	assertLive6(t, fa, e, w, cfg, reqID, fns, branch, base, baseSHA, draftName)
	if planned {
		assertLive6Plan(t, fa, reqID)
	}
}

// assertLive6Plan: two or more build steps, the one integrate step from DT-2, a planner Run.
func assertLive6Plan(t *testing.T, app *app.App, reqID string) {
	t.Helper()
	var builds, integrates, planners int
	Query(t, app, `SELECT COUNT(*) FROM steps WHERE req_id = '`+reqID+`' AND type = 'build' AND state = 'done'`, &builds)
	Query(t, app, `SELECT COUNT(*) FROM steps WHERE req_id = '`+reqID+`' AND type = 'integrate' AND state = 'done'`, &integrates)
	Query(t, app, `SELECT COUNT(*) FROM runs WHERE req_id = '`+reqID+`' AND role = 'planner' AND outcome = 'ok'`, &planners)
	t.Logf("plan: %d build steps, %d integrate step, %d successful planner runs", builds, integrates, planners)
	if builds < 2 || integrates != 1 || planners < 1 {
		t.Errorf("%d build steps, %d integrate steps, %d planner runs; want at least 2 build steps, one integrate step created by DT-2 and a successful planner run", builds, integrates, planners)
	}
}

// live6Progress reports whether the requirement is done (every step done, one
// pull request, merged) or stopped in a way the pipeline cannot leave without
// the owner (a dropped step, a wait for rescue, access or hold, a hold).
func live6Progress(app *app.App, planned bool) (done bool, stopped string) {
	held := `SELECT COUNT(*) FROM requirements WHERE hold <> 'none'`
	if planned { // hold=replan while the planner works is the plan, not a stop
		held += ` AND hold <> 'replan'`
	}
	var steps, open, dropped, holdN, prs, merged int
	err := app.Stores.Work.Read(context.Background(), func(tx *sql.Tx) error {
		for q, dst := range map[string]*int{
			`SELECT COUNT(*) FROM steps`:                       &steps,
			`SELECT COUNT(*) FROM steps WHERE state <> 'done'`: &open,
			`SELECT COUNT(*) FROM steps WHERE state = 'dropped' OR (state = 'waiting' AND reason IN ('rescue', 'access', 'hold'))`: &dropped,
			held:                                 &holdN,
			`SELECT COUNT(*) FROM pull_requests`: &prs,
			`SELECT COUNT(*) FROM pull_requests WHERE state = 'merged'`: &merged,
		} {
			if err := tx.QueryRow(q).Scan(dst); err != nil {
				return err
			}
		}
		return nil
	})
	switch {
	case err != nil:
		return false, ""
	case dropped > 0:
		return false, fmt.Sprintf("%d steps dropped or waiting for rescue/access/hold", dropped)
	case holdN > 0:
		return false, "the requirement is on hold"
	}
	return steps > 0 && open == 0 && prs == 1 && merged == 1, ""
}

// assertLive6 judges the outcome by program.
func assertLive6(t *testing.T, app *app.App, e live5Env, w *live6Watch, cfg app.Config, reqID string, fns []string, branch, base, baseSHA, draftName string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute) // hang-guard
	defer cancel()
	git, mirror := app.Git, app.Mirror.Dir

	// The requirement came from the inbox; exactly one pull request, merged.
	var status, hold, prState, headBranch string
	var prs, number int
	Query(t, app, `SELECT status, hold FROM requirements WHERE id = '`+reqID+`'`, &status, &hold)
	Query(t, app, `SELECT COUNT(*) FROM pull_requests`, &prs)
	Query(t, app, `SELECT number, state, head_branch FROM pull_requests WHERE req_id = '`+reqID+`'`, &number, &prState, &headBranch)
	if status != "submitted" || hold != "none" || prs != 1 || prState != "merged" || headBranch != branch || number == 0 {
		t.Errorf("requirement %s %s/%s; %d pull requests, ours #%d %s on %s; want submitted, one PR, merged, on %s", reqID, status, hold, prs, number, prState, headBranch, branch)
	}
	// GitHub's own view of it.
	pr, err := app.Ops.PRGet(ctx, ops.Call{Priority: gate.P2, Caller: gate.Caller{Project: "p", Stage: "layer6-assert"}}, cfg.Repo, number)
	if err != nil {
		t.Fatalf("PRGet #%d: %v", number, err)
	}
	if !pr.Merged || pr.State != "closed" || pr.Head.Ref != branch || pr.Base.Ref != base {
		t.Errorf("GitHub PR #%d: merged %v state %s head %s base %s, want merged, closed, %s -> %s", number, pr.Merged, pr.State, pr.Head.Ref, pr.Base.Ref, branch, base)
	}

	// The change is on GitHub's default branch: fetch the mirror and look.
	if err := app.Mirror.Update(ctx); err != nil {
		t.Fatalf("mirror update: %s", e.redacted(err.Error()))
	}
	head, err := app.Mirror.BranchSHA(ctx, base)
	if err != nil {
		t.Fatal(err)
	}
	if head == baseSHA {
		t.Errorf("%s did not move from %s", base, baseSHA)
	}
	for _, fn := range fns {
		for _, sym := range []string{"func " + fn + "(", "func Test" + fn + "("} {
			if out, err := git.Run(ctx, mirror, "grep", "-l", sym, head, "--", "calc/"); err != nil || strings.TrimSpace(out) == "" {
				t.Errorf("%q is not in calc/ on %s (%s): %q %v", sym, base, head, out, err)
			}
		}
	}
	// D-094: the squash commit credits the session identity, and the pipeline
	// itself deleted the requirement's remote branch.
	trailer := fmt.Sprintf("Co-authored-by: %s <%s>", cfg.SessionGit.Name, cfg.SessionGit.Email)
	if msg, err := git.Run(ctx, mirror, "log", "-1", "--format=%B", head); err != nil || !strings.Contains(msg, trailer) {
		t.Errorf("the squash commit message lacks %q: %q %v", trailer, e.redacted(msg), err)
	}
	if sha, err := app.Mirror.BranchSHA(ctx, branch); err == nil {
		t.Errorf("remote branch %s still exists at %s: the pipeline must delete it after the merge", branch, sha)
	}
	if out, err := git.Run(ctx, mirror, "rev-list", "--parents", "-n", "1", head); err != nil || len(strings.Fields(out)) != 2 {
		t.Errorf("the merge commit %s is not a squash (one parent): %q %v", head, out, err)
	}

	// The inbox: the draft moved to done/, nothing else is left. D-086: no run directory is left.
	inbox := lifecycle.InboxDir(cfg.Home)
	left, _ := os.ReadDir(inbox)
	if _, err := os.Stat(filepath.Join(inbox, "done", draftName)); err != nil || len(left) != 1 {
		t.Errorf("inbox: %d entries, draft in done/: %v; want only done/ holding the draft", len(left), err)
	}
	if runs, _ := filepath.Glob(filepath.Join(cfg.Home, "runs", "*")); len(runs) != 0 {
		t.Errorf("run directories left behind: %v", runs)
	}

	w.Lock()
	leaks := w.leaks
	w.Unlock()
	assertNoLeaks(t, app, e, cfg.Home, reqID, leaks)
	assertLive6Usage(t, app)
}

// assertLive6Usage logs the cost of every model Run and the total, and
// requires every planner, coder and reviewer Run to have stored usage with its turns.
func assertLive6Usage(t *testing.T, app *app.App) {
	t.Helper()
	var total float64
	counts := map[string]int{}
	err := app.Stores.Work.Read(context.Background(), func(tx *sql.Tx) error {
		rows, err := tx.Query(`SELECT id, role, COALESCE(model, ''), COALESCE(outcome, ''), usage FROM runs WHERE role IN ('planner', 'coder', 'reviewer') ORDER BY started_at, id`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var id, role, model, outcome string
			var usage sql.NullString
			if err := rows.Scan(&id, &role, &model, &outcome, &usage); err != nil {
				return err
			}
			counts[role]++
			var u struct {
				Turns   int     `json:"turns"`
				CostUSD float64 `json:"cost_usd"`
			}
			if !usage.Valid || json.Unmarshal([]byte(usage.String), &u) != nil || u.Turns == 0 {
				t.Errorf("%s run %s (%s) has no stored usage with turns: %v", role, id, model, usage)
				continue
			}
			total += u.CostUSD
			t.Logf("run %s %-8s %-6s outcome %-14s cost %.4f USD, %d turns", id, role, model, outcome, u.CostUSD, u.Turns)
		}
		return rows.Err()
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("total model cost: %.4f USD over %d planner, %d coder and %d reviewer runs", total, counts["planner"], counts["coder"], counts["reviewer"])
	if counts["coder"] == 0 || counts["reviewer"] == 0 {
		t.Errorf("model runs: %v, want at least one coder and one reviewer run", counts)
	}
}
