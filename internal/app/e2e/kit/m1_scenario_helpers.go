package kit

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/app"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/harness/api"
	"github.com/andrewrong/foreman/internal/harness/scripted"
	"github.com/andrewrong/foreman/internal/pipeline/state"
)

// ScriptQueue hands out one scripted-model script per Run: the n-th launch of
// a role gets the n-th pushed script, and the last one repeats.
type ScriptQueue struct {
	T      *testing.T
	Dir    string
	ByRole map[api.Role][]string
	mu     sync.Mutex
	launch map[api.Role]int
	first  map[api.Role]chan struct{}
}

// FirstLaunch is closed once the first script of the role was handed out, so a
// test can wait for the launch itself instead of guessing a tick count.
func (q *ScriptQueue) FirstLaunch(role api.Role) <-chan struct{} {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.firstLocked(role)
}

func (q *ScriptQueue) firstLocked(role api.Role) chan struct{} {
	if q.first[role] == nil {
		q.first[role] = make(chan struct{})
	}
	return q.first[role]
}

// Launches is how many scripts of the role were handed out so far; the
// session goroutines and the test goroutine both use it.
func (q *ScriptQueue) Launches(role api.Role) int {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.launch[role]
}

func (q *ScriptQueue) Push(role api.Role, sc scripted.Script) {
	q.T.Helper()
	raw, err := json.Marshal(sc)
	if err != nil {
		q.T.Fatal(err)
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	p := filepath.Join(q.Dir, fmt.Sprintf("%s%d.json", role, len(q.ByRole[role])))
	if err := os.WriteFile(p, raw, 0o600); err != nil {
		q.T.Fatal(err)
	}
	q.ByRole[role] = append(q.ByRole[role], p)
}

// Pick is Config.ScriptFor.
func (q *ScriptQueue) Pick(role api.Role, _ string) string {
	q.mu.Lock()
	defer q.mu.Unlock()
	list := q.ByRole[role]
	if len(list) == 0 {
		return ""
	}
	i := q.launch[role]
	if q.launch[role] == 0 {
		close(q.firstLocked(role))
	}
	q.launch[role]++
	return list[min(i, len(list)-1)]
}

func NewScriptQueue(t *testing.T) *ScriptQueue {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "fq")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	return &ScriptQueue{T: t, Dir: dir, ByRole: map[api.Role][]string{}, launch: map[api.Role]int{}, first: map[api.Role]chan struct{}{}}
}

// commitsScript writes files, commits them and writes resultJSON as the run's
// result; the coder and the author differ only in that content.
func commitsScript(msg string, files map[string]string, resultJSON string) scripted.Script {
	names := make([]string, 0, len(files))
	for n := range files {
		names = append(names, n)
	}
	sort.Strings(names)
	var acts []scripted.Action
	for _, n := range names {
		acts = append(acts, scripted.Action{Write: &scripted.Write{Path: n, Content: files[n]}})
	}
	acts = append(acts,
		scripted.Action{Git: []string{"add", "-A"}},
		scripted.Action{Git: []string{"commit", "-q", "-m", msg}},
		scripted.Action{Write: &scripted.Write{Path: "$RUN_DIR/result.json", Content: resultJSON}},
		scripted.Action{Finish: &scripted.Finish{Turns: 2, Input: 100, Output: 20, Text: "done"}})
	return scripted.Script{Actions: acts}
}

// CoderCommits writes files, commits them and reports ok.
func CoderCommits(msg string, files map[string]string) scripted.Script {
	return commitsScript(msg, files, `{"schema_version":1,"run_id":"{{RUN_ID}}","role":"coder","status":"ok","commits":["{{HEAD}}"],`+
		`"acceptance":[{"id":"A1","result":"pass","evidence":"go test"}]}`)
}

// AuthorCommits is the author session of the test_planning stage (D-247): it
// commits the given files and reports a test plan mapping item A1 to TestSum.
func AuthorCommits(msg string, files map[string]string) scripted.Script {
	return commitsScript(msg, files, `{"schema_version":1,"run_id":"{{RUN_ID}}","role":"author","status":"ok","commits":["{{HEAD}}"],`+
		`"test_plan":[{"item":"A1","tests":[{"name":"TestSum","file":"sum_test.go","asserts":"Sum(1, 2) returns 3"}]}]}`)
}

// CoderObjects reports that the author's tests cannot be satisfied (D-249): no
// commits, status objection and the reason as the note.
func CoderObjects(note string) scripted.Script {
	return scripted.Script{Actions: []scripted.Action{
		{Write: &scripted.Write{Path: "$RUN_DIR/result.json", Content: `{"schema_version":1,"run_id":"{{RUN_ID}}","role":"coder","status":"objection","note":` + strconv.Quote(note) + `}`}},
		{Finish: &scripted.Finish{Turns: 1, Input: 10, Output: 2, Text: "objection"}},
	}}
}

// CoderBadResult exits cleanly after writing a result.json that fails
// validation (PP-4: bad_result, not infra).
func CoderBadResult() scripted.Script {
	return scripted.Script{Actions: []scripted.Action{
		{Write: &scripted.Write{Path: "$RUN_DIR/result.json", Content: `{"schema_version":1,"role":"coder","status":"ok"}`}},
		{Finish: &scripted.Finish{Turns: 1, Input: 10, Output: 2, Text: "oops"}},
	}}
}

// ReviewerSays writes a reviewer result; findings are blocking, at path:line.
func ReviewerSays(verdict, path string, line int, problems ...string) scripted.Script {
	var fs []string
	for _, p := range problems {
		fs = append(fs, fmt.Sprintf(`{"scope":%q,"severity":"blocking","location":{"path":%q,"line":%d},"problem":%q,"close_when":"the finding no longer applies"}`,
			Step1, path, line, p))
	}
	return scripted.Script{Actions: []scripted.Action{
		{Write: &scripted.Write{Path: "$RUN_DIR/result.json", Content: `{"schema_version":1,"run_id":"{{RUN_ID}}","role":"reviewer","status":"ok","verdict":"` +
			verdict + `","findings":[` + strings.Join(fs, ",") + `]}`}},
		{Finish: &scripted.Finish{Turns: 1, Input: 50, Output: 5, Text: verdict}},
	}}
}

// Scenario is one composed daemon with the fast-lane requirement seeded and
// a script queue per role; tests drive it tick by tick.
type Scenario struct {
	T    *testing.T
	F    *Fixture
	App  *app.App
	Clk  *clock.Fake
	Gh   *FakeGitHub
	Q    *ScriptQueue
	Rows []string
	// trace is "<step id> <RowID>" per step transition, in order.
	Trace []string
	Cfg   app.Config
}

func (s *Scenario) Tick() {
	s.T.Helper()
	s.Clk.Advance(time.Second)
	if _, err := s.App.Sched.Tick(context.Background()); err != nil {
		s.T.Fatalf("tick: %v", err)
	}
	s.App.Sched.WaitSessions() // a real process exit, not a sleep
}

// Until ticks until cond holds, failing after max ticks.
func (s *Scenario) Until(max int, what string, cond func() bool) {
	s.T.Helper()
	for i := 0; i < max; i++ {
		if cond() {
			return
		}
		// D-119: GitHub is polled at most once a minute per step; waiting for
		// it takes simulated time, so a loop iteration is one daemon tick
		// (app.DefaultTick) rather than one second.
		s.Clk.Advance(app.DefaultTick - time.Second)
		s.Tick()
	}
	if !cond() {
		s.T.Fatalf("%s: not reached after %d ticks; rows %v", what, max, s.Rows)
	}
}

func (s *Scenario) AllDone() bool {
	var open int
	Query(s.T, s.App, `SELECT COUNT(*) FROM requirements WHERE flow = 'blueprint' AND COALESCE(json_extract(bp, '$.state'), 'drafted') NOT IN ('done', 'dropped')`, &open)
	return open == 0
}

func (s *Scenario) StepPos(id string) (st, stage, reason string) {
	Query(s.T, s.App, fmt.Sprintf(`SELECT state, stage, COALESCE(reason, '') FROM steps WHERE id = '%s'`, id), &st, &stage, &reason)
	return
}

func (s *Scenario) Counter(id, name string) int {
	var raw string
	Query(s.T, s.App, fmt.Sprintf(`SELECT counters FROM steps WHERE id = '%s'`, id), &raw)
	m := map[string]int{}
	if err := json.Unmarshal([]byte(raw), &m); err != nil {
		s.T.Fatal(err)
	}
	return m[name]
}

// RunsOf lists the Runs of a role, oldest first (run ids are not ordered, so
// by start time then rowid).
func (s *Scenario) RunsOf(role string) []RunInfo {
	s.T.Helper()
	var out []RunInfo
	err := s.App.Stores.Work.Read(context.Background(), func(tx *sql.Tx) error {
		rows, err := tx.Query(`SELECT id, COALESCE(model, ''), status, COALESCE(outcome, '') FROM runs WHERE role = ? ORDER BY started_at, LENGTH(id), id`, role)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var r RunInfo
			if err := rows.Scan(&r.ID, &r.Model, &r.Status, &r.Outcome); err != nil {
				return err
			}
			out = append(out, r)
		}
		return rows.Err()
	})
	if err != nil {
		s.T.Fatal(err)
	}
	return out
}

// ContextOf reads the context.md the Run's session was given.
func (s *Scenario) ContextOf(runID string) map[string]string {
	s.T.Helper()
	raw, err := os.ReadFile(s.ArchivePath(runID, "context.md"))
	if err != nil {
		s.T.Fatal(err)
	}
	return Sections(string(raw))
}

// InvocationModel is the model the harness invocation of a Run carried: the
// scripted child echoes it in the stream's init line.
func (s *Scenario) InvocationModel(runID string) string {
	s.T.Helper()
	raw, err := os.ReadFile(s.ArchivePath(runID, "stdout.log"))
	if err != nil {
		s.T.Fatal(err)
	}
	first, _, _ := strings.Cut(string(raw), "\n")
	var init struct {
		Subtype string `json:"subtype"`
		Model   string `json:"model"`
	}
	if err := json.Unmarshal([]byte(first), &init); err != nil || init.Subtype != "init" {
		s.T.Fatalf("stdout.log of %s starts with %q", runID, first)
	}
	return init.Model
}

// WantRows checks that want is a subsequence of the transitions so far and
// logs the RowIDs.
func (s *Scenario) WantRows(want ...string) {
	s.T.Helper()
	s.T.Logf("RowIDs hit: %s", strings.Join(s.Rows, " "))
	pos := 0
	for _, r := range s.Rows {
		if pos < len(want) && r == want[pos] {
			pos++
		}
	}
	if pos != len(want) {
		s.T.Errorf("rows %v do not contain %v in order", s.Rows, want)
	}
}

func (s *Scenario) Count(row string) int {
	n := 0 // not strings.Count: " S50 S50 " has overlapping matches
	for _, r := range s.Rows {
		if r == row {
			n++
		}
	}
	return n
}

func (s *Scenario) SessionHead() string {
	s.T.Helper()
	out, err := s.F.Git.Line(context.Background(), filepath.Join(s.F.Home, "projects", "p", "sessions", ReqID), "rev-parse", "HEAD")
	if err != nil {
		s.T.Fatal(err)
	}
	return out
}

func (s *Scenario) RawContext(runID string) string {
	s.T.Helper()
	raw, err := os.ReadFile(s.ArchivePath(runID, "context.md"))
	if err != nil {
		s.T.Fatal(err)
	}
	return string(raw)
}

func NewScenario(t *testing.T) *Scenario { return NewScenarioSeeded(t, Seed) }

// NewScenarioSeeded is newScenario with another requirement and step set.
func NewScenarioSeeded(t *testing.T, seedFn func(*testing.T, *app.App, clock.Clock)) *Scenario {
	t.Helper()
	return NewScenarioTuned(t, seedFn, nil)
}

// NewScenarioTuned is NewScenarioSeeded with a last look at the Config before
// the daemon is composed (tune may be nil).
func NewScenarioTuned(t *testing.T, seedFn func(*testing.T, *app.App, clock.Clock), tune func(*app.Config)) *Scenario {
	t.Helper()
	return newScenario(t, seedFn, tune, "")
}

// NewScenarioTarget is NewScenario for a project whose target_branch is
// target, a branch that differs from the default branch (D-205).
func NewScenarioTarget(t *testing.T, target string) *Scenario {
	t.Helper()
	return newScenario(t, Seed, nil, target)
}

func newScenario(t *testing.T, seedFn func(*testing.T, *app.App, clock.Clock), tune func(*app.Config), target string) *Scenario {
	t.Helper()
	f := NewFixture(t)
	if target != "" {
		f.DivergeTarget(target)
	}
	s := &Scenario{T: t, F: f, Clk: clock.NewFake(time.Unix(1_800_000_000, 0)), Q: NewScriptQueue(t)}
	gh, ghURL := NewFakeGitHub(t, func(branch string) string { return f.RemoteSHA("refs/heads/" + branch) })
	s.Gh = gh
	gh.UpdateBranch = f.GithubUpdateBranch
	cfg := f.Config(s.Clk, ghURL, func(stepID string, ev state.Event, out state.Outcome) {
		s.ArchiveRuns() // the Transition comes before the run directory is removed (D-086)
		s.Rows = append(s.Rows, out.RowID)
		s.Trace = append(s.Trace, stepID+" "+out.RowID)
		t.Logf("transition %-8s %-14s -> RowID %-8s state=%s stage=%s reason=%s", stepID, ev.Name, out.RowID, out.To.State, out.To.Stage, out.To.Reason)
	})
	cfg.Models = map[string]string{"coder": "sonnet", "reviewer": "opus"}
	cfg.ScriptFor = s.Q.Pick
	cfg.Guardrails = RepoGuardrails(t)
	if tune != nil {
		tune(&cfg)
	}
	s.Cfg = cfg
	app, err := app.Compose(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { app.Close() })
	s.App = app
	seedFn(t, app, s.Clk)
	return s
}

type RunInfo struct{ ID, Model, Status, Outcome string }

func Models(rs []RunInfo) []string {
	var out []string
	for _, r := range rs {
		out = append(out, r.Model)
	}
	return out
}

// Sections splits a context.md into its "## title" sections.
func Sections(md string) map[string]string {
	out := map[string]string{}
	var title string
	var body []string
	flush := func() {
		if title != "" {
			out[title] = strings.TrimSpace(strings.Join(body, "\n"))
		}
	}
	for _, line := range strings.Split(md, "\n") {
		if t, ok := strings.CutPrefix(line, "## "); ok {
			flush()
			title, body = t, nil
			continue
		}
		body = append(body, line)
	}
	flush()
	return out
}

// DiffFiles lists the files of a rendered diff section ("diff --git a/x b/x").
func DiffFiles(section string) []string {
	var out []string
	for _, line := range strings.Split(section, "\n") {
		if rest, ok := strings.CutPrefix(line, "diff --git a/"); ok {
			name, _, _ := strings.Cut(rest, " b/")
			if !slices.Contains(out, name) {
				out = append(out, name)
			}
		}
	}
	sort.Strings(out)
	return out
}
