package app

import (
	"context"
	"database/sql"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/app/failure"
	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/config/schema"
	"github.com/andrewrong/foreman/internal/forge/ops"
	"github.com/andrewrong/foreman/internal/pipeline/lifecycle"
	"github.com/andrewrong/foreman/internal/pipeline/recover"
	"github.com/andrewrong/foreman/internal/pipeline/sched"
	"github.com/andrewrong/foreman/internal/pipeline/state"
	"github.com/andrewrong/foreman/internal/resource/gate"
	"github.com/andrewrong/foreman/internal/resource/ledger"
	"github.com/andrewrong/foreman/internal/resource/meter"
	"github.com/andrewrong/foreman/internal/spec/model"
	stagecheck "github.com/andrewrong/foreman/internal/stage/check"
	"github.com/andrewrong/foreman/internal/store/sqlite"
	wsgit "github.com/andrewrong/foreman/internal/workspace/git"
)

// healthStages are stand-ins for the stages of one project: they only count
// the code sessions that are started.
type healthStages struct{ starts int }

func (*healthStages) Timeout() time.Duration { return time.Minute }
func (h *healthStages) Start(context.Context, sched.SessionJob, func() error) (sched.Proc, error) {
	h.starts++
	return nil, nil
}
func (*healthStages) Collect(context.Context, sched.SessionJob, sched.Proc, bool) (model.Event, error) {
	return model.Event{}, nil
}

type healthForge struct{}

func (healthForge) EnsureFresh(context.Context) error       { return nil }
func (healthForge) RefreshBase(context.Context, sched.Call) {}

type healthWorkspace struct{}

func (healthWorkspace) CreateSessionRepo(_ context.Context, _, dir string) (string, error) {
	return dir, nil
}
func (healthWorkspace) Diff(context.Context, sched.DiffSpec) string { return "" }

type healthCheck struct{}

func (healthCheck) Run(context.Context, sched.CheckJob) (model.Event, error) {
	return model.Event{}, nil
}

type healthIntegrate struct{}

func (healthIntegrate) Run(context.Context, sched.IntegrateJob) (sched.IntegrateResult, error) {
	return sched.IntegrateResult{}, nil
}

type healthMerge struct{}

func (healthMerge) Run(context.Context, sched.MergeJob) (sched.MergeResult, error) {
	return sched.MergeResult{}, nil
}

type noProcs struct{}

func (noProcs) ReadPid(string) (recover.PidFile, bool, error) { return recover.PidFile{}, false, nil }
func (noProcs) Alive(recover.PidFile) bool                    { return false }
func (noProcs) ForgetPid(string) error                        { return nil }
func (noProcs) KillRun(string) ([]int, error)                 { return nil, nil }

// scriptedHealth stands in for the L0 run on a head: it answers from the set
// of heads that are broken, and counts its runs.
type scriptedHealth struct {
	head   string
	broken map[string]bool // environment-class failure
	// failing are heads whose own tests fail (not environment-class).
	failing map[string][]stagecheck.PkgFailure
	runs    []string
}

func (s *scriptedHealth) ready(context.Context) (string, bool, error) { return s.head, true, nil }

func (s *scriptedHealth) run(_ context.Context, sha string) (stagecheck.Health, error) {
	s.runs = append(s.runs, sha)
	if s.broken[sha] {
		return stagecheck.Health{Head: sha, Env: true, Command: []string{"go", "test", "./..."}, LogTail: "--- FAIL: TestBind\nlisten tcp 127.0.0.1:0: bind: operation not permitted"}, nil
	}
	if fs := s.failing[sha]; fs != nil {
		return stagecheck.Health{Head: sha, Command: []string{"go", "test", "./..."}, Failing: fs, LogTail: "--- FAIL: TestSum"}, nil
	}
	return stagecheck.Health{OK: true, Head: sha}, nil
}

type healthRig struct {
	t      *testing.T
	clk    *clock.Fake
	stores *sqlite.Stores
	sched  *sched.Scheduler
	app    *App
	home   string
	a, b   *healthStages
	script *scriptedHealth
	issues *failure.IssueLog
	brk    *failure.Breaker
	clean  *fakeCleaner
}

// newHealthRig serves two projects with one scheduler; only project a has a
// health check, answering from script.
func newHealthRig(t *testing.T) *healthRig {
	t.Helper()
	clk := clock.NewFake(time.Unix(1_800_000_000, 0))
	stores, err := sqlite.Open(context.Background(), filepath.Join(t.TempDir(), "db"), clk)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { stores.Close() })
	r := &healthRig{t: t, clk: clk, stores: stores, home: t.TempDir(), a: &healthStages{}, b: &healthStages{},
		script: &scriptedHealth{head: "a1a1a1a1a1a1a1a1", broken: map[string]bool{}, failing: map[string][]stagecheck.PkgFailure{}}}
	if err := os.MkdirAll(filepath.Join(r.home, "db"), 0o700); err != nil {
		t.Fatal(err)
	}
	r.issues = failure.NewIssueLog(r.home, clk)
	r.brk = failure.NewBreaker(stores.Global, clk, r.issues, "v1", "c1")
	r.clean = &fakeCleaner{}
	eng := state.NewEngine(clk, state.Config{})
	ha := r.newHealth("cfg-1")
	mc := meter.DefaultConfig()
	mc.SessionSlots = 4
	meters := meter.NewStore()
	project := func(name string, st *healthStages, open func() bool) sched.Project {
		return sched.Project{Name: name, Forge: healthForge{}, Workspace: healthWorkspace{}, Code: st, Review: &healthStages{},
			Check: healthCheck{}, Integrate: healthIntegrate{}, Merge: healthMerge{}, CodeOpen: open, Cleanup: r.clean}
	}
	r.sched, err = sched.New(sched.Deps{DB: stores.Work, Engine: eng, Clock: clk, Halted: func() bool { return r.app.holdSessions(Config{Home: r.home, Clock: clk})() },
		Gate: gate.New(gate.Options{Clock: clk, Config: mc, Meters: meters, Ledger: ledger.New()}), Meters: meters,
		Home: r.home, Procs: noProcs{}, Projects: []sched.Project{project("a", r.a, ha.Open), project("b", r.b, nil)}})
	if err != nil {
		t.Fatal(err)
	}
	r.app = &App{Sched: r.sched, Stores: stores, Engine: eng, issues: r.issues, breaker: r.brk, Projects: []*Project{{ProjectID: "a", health: ha, Repo: ops.Repo{Owner: "acme", Name: "a"}}, {ProjectID: "b", Repo: ops.Repo{Owner: "acme", Name: "b"}}}}
	return r
}

// newHealth is project a's health state over the rig's database, as a daemon
// start builds it (config identifies the settings the verdicts depend on).
func (r *healthRig) newHealth(config string) *failure.Health {
	h := &failure.Health{DB: r.stores.Global, Clock: r.clk, Project: "a", Config: config, Enabled: true,
		Head: r.script.ready, Run: r.script.run, Issues: r.issues}
	rep := &failure.Repairs{DB: r.stores.Global, Clock: r.clk, Sched: func() *sched.Scheduler { return r.sched }, Logf: r.t.Logf}
	h.Repair = func(ctx context.Context, step string, fs []stagecheck.PkgFailure) bool {
		return rep.Report(ctx, "a", step, fs)
	}
	if err := h.Load(context.Background()); err != nil {
		r.t.Fatal(err)
	}
	return h
}

func (r *healthRig) submit(reqID string) {
	r.t.Helper()
	draft := map[string]any{"schema_version": 1, "req_id": reqID, "size": "s", "ready": true, "kind": "behavior", "layers": []string{"compute"}, "est_lines": 100,
		"spec": map[string]any{"title": "add Min", "goal": "Package calc gains Min.", "current": []any{},
			"change": []any{"calc/calc.go"},
			"outcome": []any{map[string]any{"id": "A1", "ears": "当调用 Min(2, 3) 时，系统应当返回 2",
				"verify": "test", "verify_detail": "go test ./calc/... runs TestMin", "sandbox_ok": true}}},
		"single_step": map[string]any{"goal": "add func Min to calc", "acceptance": []any{"A1"}, "touches": []any{"calc"}}}
	raw, err := json.Marshal(draft)
	if err != nil {
		r.t.Fatal(err)
	}
	if err := os.MkdirAll(lifecycle.InboxDir(r.home), 0o700); err != nil {
		r.t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(lifecycle.InboxDir(r.home), reqID+".json"), raw, 0o600); err != nil {
		r.t.Fatal(err)
	}
}

func (r *healthRig) tick() {
	r.t.Helper()
	if _, err := r.sched.Tick(context.Background()); err != nil {
		r.t.Fatal(err)
	}
}

func (r *healthRig) stepState(id string) (st string) {
	r.t.Helper()
	err := r.stores.Work.Read(context.Background(), func(tx *sql.Tx) error {
		return tx.QueryRow(`SELECT state FROM steps WHERE id = ?`, id).Scan(&st)
	})
	if err != nil {
		r.t.Fatal(err)
	}
	return st
}

// endRuns ends every Run, so that the project is idle again.
func (r *healthRig) endRuns() {
	r.t.Helper()
	err := r.stores.Work.Write(context.Background(), func(tx *sql.Tx) error {
		_, err := tx.Exec(`UPDATE runs SET status = 'ended' WHERE status IN ('pending', 'running')`)
		return err
	})
	if err != nil {
		r.t.Fatal(err)
	}
}

// test:project-health-gates-code (D-104 ②): a project whose default branch
// fails its L0 gets no new code session while another project's are
// dispatched; the failure is shown in Chinese for `foreman status`, it
// survives a restart, and a passing check on a later head resumes dispatch.
func TestProjectHealthGatesCode(t *testing.T) {
	ctx := context.Background()
	r := newHealthRig(t)
	bad, good := r.script.head, "b2b2b2b2b2b2b2b2"
	r.script.broken[bad] = true

	if !r.app.HealthTick(ctx, io.Discard) {
		t.Fatal("first health check did not run on an idle daemon")
	}
	r.submit("R-a-1")
	r.submit("R-b-1")
	r.tick()
	if r.b.starts != 1 || r.a.starts != 0 {
		t.Fatalf("code sessions: a %d, b %d; want only the healthy project's", r.a.starts, r.b.starts)
	}
	if st := r.stepState("R-a-1/S1"); st != "queued" {
		t.Errorf("gated step is %q, want it to stay queued", st)
	}
	lines := r.app.HealthLines()
	if len(lines) < 2 || lines[0] != "项目 a 体检未通过（a1a1a1a）：go test ./..." || lines[1] != "  --- FAIL: TestBind" {
		t.Errorf("status lines %q", lines)
	}

	// A restart does not unblock the project: the verdict is persisted.
	restarted := r.newHealth("cfg-1")
	if restarted.Open() || len(restarted.Lines()) == 0 {
		t.Fatal("a restarted daemon forgot the failed health check")
	}
	r.tick()
	if r.a.starts != 0 {
		t.Fatalf("project a started a code session while unhealthy (%d)", r.a.starts)
	}

	// Sessions are active: no new check starts, whatever the head and the day.
	r.script.head = good
	r.clk.Advance(48 * time.Hour)
	if r.app.HealthTick(ctx, io.Discard) {
		t.Fatal("a health check started while a session was active")
	}
	r.endRuns()
	if !r.app.HealthTick(ctx, io.Discard) {
		t.Fatal("the health check did not run once idle, on a new head after a day")
	}
	if got := r.app.HealthLines(); len(got) != 0 {
		t.Errorf("status lines after a passing check: %q", got)
	}
	r.tick()
	if r.a.starts != 1 {
		t.Errorf("project a code sessions %d after recovery, want dispatch to resume", r.a.starts)
	}
}

// D-104 ①: a head is checked once, a project at most once a day, and a project
// never checked (or checked under other settings) at once.
func TestProjectHealthSchedule(t *testing.T) {
	ctx := context.Background()
	r := newHealthRig(t)
	ha := r.app.Projects[0].health
	due := func(h *failure.Health) bool {
		t.Helper()
		_, ok, err := h.Due(ctx)
		if err != nil {
			t.Fatal(err)
		}
		return ok
	}
	if !due(ha) {
		t.Fatal("a project never checked is not due")
	}
	r.app.HealthTick(ctx, io.Discard)
	if len(r.script.runs) != 1 || due(ha) {
		t.Fatalf("after the check: %d runs, due %v; want 1 run and the head done", len(r.script.runs), due(ha))
	}
	r.app.HealthTick(ctx, io.Discard)
	if len(r.script.runs) != 1 {
		t.Errorf("the same head was checked twice: %q", r.script.runs)
	}

	r.script.head = "c3c3c3c3c3c3c3c3"
	r.clk.Advance(23 * time.Hour)
	if due(ha) {
		t.Error("a second check within a day is due")
	}
	r.clk.Advance(2 * time.Hour)
	if !due(ha) {
		t.Error("a new head a day later is not due")
	}

	// A restart with other settings (l0 commands, local_bind, foreman version)
	// checks again at once, even on the same head within the day.
	r.app.HealthTick(ctx, io.Discard)
	if len(r.script.runs) != 2 {
		t.Fatalf("runs %q, want the new head checked", r.script.runs)
	}
	if same := r.newHealth("cfg-1"); due(same) {
		t.Error("a restart with the same settings is due")
	}
	if changed := r.newHealth("cfg-2"); !due(changed) {
		t.Error("a restart with changed settings is not due")
	}
	healthRunsConfiguredChecks(t)
}

// composeHealth is project p of a real Compose over a local remote, configured
// the way the daemon configures it from a project file: l0 commands and [[ci]]
// checks through schema.ProfileOverrides (D-167).
func composeHealth(t *testing.T, ci ...schema.CICheck) (*Project, string) {
	t.Helper()
	hub := newWorkflowHub(t)
	hub.set("secrets.yml", scanWorkflow)
	cfg := Config{Home: shortHome(t), Project: "p", Repo: ops.Repo{Owner: "acme", Name: "widgets"},
		Remote:     seedRemoteFiles(t, shortHome(t), map[string]string{"go.mod": "module example.test/x\n\ngo 1.21\n", "a.go": "package x\n"}),
		GitHubBase: hub.srv.URL, GitHubToken: "test-token", Clock: clock.NewFake(time.Unix(1_800_000_000, 0)), Harness: "scripted",
		Models:     map[string]string{},
		SessionGit: wsgit.Identity{Name: "foreman-session", Email: "foreman-session@users.noreply.example"},
		Path:       wsgit.SystemPath(), Ledger: ledger.New(),
		L0: [][]string{{"true"}}, Profile: schema.ProfileOverrides(schema.Project{CI: ci})}
	a, err := Compose(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.Close() })
	p := a.Projects[0]
	head, err := p.Mirror.BranchSHA(context.Background(), "main")
	if err != nil {
		t.Fatal(err)
	}
	return p, head
}

// healthRunsConfiguredChecks: a project's [[ci]] l0 commands are part of its
// health check, and changing them makes a check due again (D-104, D-167).
func healthRunsConfiguredChecks(t *testing.T) {
	t.Helper()
	ctx := context.Background()
	failing := schema.CICheck{Name: "agents", L0: []string{"test", "-s", "AGENTS.md"}}
	p, head := composeHealth(t, failing)
	rec, err := p.health.Check(ctx, head)
	if err != nil {
		t.Fatal(err)
	}
	if rec.OK || strings.Join(rec.Command, " ") != "test -s AGENTS.md" {
		t.Fatalf("health of a clean main whose [[ci]] l0 fails: ok=%v command=%q detail=%q", rec.OK, rec.Command, rec.Detail)
	}
	if !p.health.Open() {
		t.Error("a failure of the project's own check closed the code gate")
	}

	passing, _ := composeHealth(t, schema.CICheck{Name: "agents", L0: []string{"true"}})
	if passing.health.Config == p.health.Config {
		t.Error("a changed [[ci]] entry left the health config as it was")
	}
	again, _ := composeHealth(t, failing)
	if again.health.Config != p.health.Config {
		t.Error("the same [[ci]] entry gives another health config")
	}
}
