package client

import (
	"bytes"
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/api/server"
	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/pipeline/state"
	"github.com/andrewrong/foreman/internal/spec/model"
	"github.com/andrewrong/foreman/internal/store/sqlite"
)

func tnow() time.Time { return time.Date(2026, 11, 28, 10, 0, 0, 0, time.UTC) }

func fixture() server.Status {
	return server.Status{
		Now: tnow(), Daemon: server.DaemonUp, HeartbeatAt: tnow().Add(-12 * time.Second),
		StartupKnown: true, Startup: []string{"lock: ok", "integrity: ok"},
		Requirements: []server.Req{{ID: "R1", Title: "add status", Priority: "P1", Phase: "building", Hold: "none",
			Step: "R1/S2", State: "running", Stage: "code", LastRun: tnow().Add(-4 * time.Minute),
			LastRole: "coder", LastModels: []string{"claude-opus-4-7", "claude-haiku-4-5"}},
			{ID: "R2", Title: "waits", Priority: "P2", Phase: "building", Hold: "owner",
				Step: "R2/S1", State: "waiting", Stage: "code", Reason: "hold", LastRun: tnow().Add(-26 * time.Hour)}},
		Sessions: []server.Session{{RunID: "r1", ReqID: "R1", Role: "coder", Model: "claude-sonnet-5-5", Status: "running", Pid: 4242, Alive: true, StartedAt: tnow().Add(-192 * time.Second)}},
		Waiting: []server.Wait{{Kind: "ask", ReqID: "R2", Ref: "Q-p-1 H4", Text: "extend budget?", Deadline: tnow().Add(50 * time.Hour)},
			{Kind: "hold", ReqID: "R2", Ref: "owner"}},
		Cost: server.Cost{TodayUSD: 1.234, TodayRuns: 4, WeekUSD: 9.5, WeekRuns: 31},
	}
}

func TestStatusRenderUp(t *testing.T) {
	want := `foreman status  2026-11-28 10:00:00 +0000
daemon: up  last heartbeat 12s ago

startup checks
  lock: ok
  integrity: ok

requirements (2 active)
  R1  P1  building  step R1/S2 running/code
      "add status"  last run 4m00s ago  上次 coder 实际模型 claude-opus-4-7、claude-haiku-4-5
  R2  P2  building  step R2/S1 waiting/code (hold)  hold=owner
      "waits"  last run 1d02h ago

sessions (1 running)
  r1  coder  claude-sonnet-5-5  R1  elapsed 3m12s  pid 4242 存活

waiting on owner (2)
  ask  R2  Q-p-1 H4  "extend budget?"  due in 2d02h
  hold  R2  owner

cost (USD, local time, week starts Monday)
  today  $1.23  (4 runs)
  week   $9.50  (31 runs)
`
	if got := Render(fixture(), time.UTC); got != want {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}
}

// D-104: an unhealthy project is listed under its own heading; a healthy
// daemon prints no such heading.
func TestStatusRenderShowsUnhealthyProjects(t *testing.T) {
	st := fixture()
	if strings.Contains(Render(st, time.UTC), "项目体检") {
		t.Error("the health heading is shown without an unhealthy project")
	}
	st.Health = []string{"项目 optdesk 体检未通过（abc1234）：go test ./...", "  --- FAIL: TestBind"}
	got := Render(st, time.UTC)
	if !strings.Contains(got, "\n项目体检\n  项目 optdesk 体检未通过（abc1234）：go test ./...\n    --- FAIL: TestBind\n") {
		t.Errorf("render lacks the unhealthy project:\n%s", got)
	}
}

// The drain line says why nothing is dispatched, what the daemon waits for and
// until when; there is none once the drain is over (D-140).
func TestStatusRenderShowsDrain(t *testing.T) {
	st := fixture()
	if got := Render(st, time.UTC); strings.Contains(got, "排空") {
		t.Fatalf("drain line without a drain:\n%s", got)
	}
	until := tnow().Add(time.Hour)
	st.Drain = &server.DrainInfo{Draining: true, WaitingOn: []string{"merge run r1"}, Until: until}
	got := Render(st, time.UTC)
	for _, want := range []string{"部署排空中", "运行中的会话继续，切换后接管", "merge run r1", until.Format("01-02 15:04")} {
		if !strings.Contains(got, want) {
			t.Errorf("status lacks %q:\n%s", want, got)
		}
	}
}

// test:status-shows-config-revision (D-161, the render half): the revision in
// force and the files waiting for a restart are shown; no section without them.
func TestStatusRenderShowsConfigRevision(t *testing.T) {
	st := fixture()
	if got := Render(st, time.UTC); strings.Contains(got, "配置") {
		t.Fatalf("config section without lines:\n%s", got)
	}
	st.Config = []string{"配置 revision：7", "配置已改，需重启生效（foreman restart）：runtime.toml"}
	got := Render(st, time.UTC)
	for _, want := range []string{"\n配置\n  配置 revision：7\n", "配置已改，需重启生效", "runtime.toml"} {
		if !strings.Contains(got, want) {
			t.Errorf("status lacks %q:\n%s", want, got)
		}
	}
}

// test:status-render-shows-cache-size (D-385): one short line per project
// under its own heading, no section without lines.
func TestStatusRenderShowsCacheSize(t *testing.T) {
	st := fixture()
	if got := Render(st, time.UTC); strings.Contains(got, "项目缓存") {
		t.Fatalf("cache section without lines:\n%s", got)
	}
	st.Caches = []string{"optdesk  11.2 GiB", "math-trainer  0.4 GiB"}
	got := Render(st, time.UTC)
	if want := "\n项目缓存\n  optdesk  11.2 GiB\n  math-trainer  0.4 GiB\n"; !strings.Contains(got, want) {
		t.Errorf("status lacks %q:\n%s", want, got)
	}
}

// Directories left behind are listed under their own heading, none without lines (D-565).
// test:status-render-shows-checkouts (D-565)
func TestStatusRenderShowsCheckouts(t *testing.T) {
	st := fixture()
	if got := Render(st, time.UTC); strings.Contains(got, "项目目录") {
		t.Fatalf("checkout section without lines:\n%s", got)
	}
	st.Checkouts = []string{"alpha（/p/alpha）：项目目录落后 2 个提交、未更新：有未提交的改动"}
	got := Render(st, time.UTC)
	if want := "\n项目目录\n  alpha（/p/alpha）：项目目录落后 2 个提交、未更新：有未提交的改动\n"; !strings.Contains(got, want) {
		t.Errorf("status lacks %q:\n%s", want, got)
	}
}

func TestStatusRenderDown(t *testing.T) {
	st := fixture()
	st.Daemon, st.StartupKnown, st.Startup = server.DaemonDown, false, nil
	st.HeartbeatAt = tnow().Add(-7 * time.Minute)
	got := Render(st, time.UTC)
	for _, want := range []string{"daemon: DOWN (not running)  last heartbeat 7m00s ago", "startup checks\n  unavailable"} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in:\n%s", want, got)
		}
	}
	st.DBUnavailable = "no such file"
	st.HeartbeatAt = time.Time{}
	got = Render(st, time.UTC)
	if !strings.Contains(got, "no heartbeat") || !strings.Contains(got, "database unavailable: no such file") || strings.Contains(got, "requirements (") {
		t.Errorf("db unavailable:\n%s", got)
	}
}

func seed(t *testing.T, db *sqlite.DB) {
	t.Helper()
	stmts := []string{
		`INSERT INTO runs (id, req_id, role, status, model, spec_version, dir, config_rev, started_at, usage, pid, pid_start)
			VALUES ('r1', 'R1', 'coder', 'running', 'claude-sonnet-5-5', 1, 'd', 1, '2026-11-28T09:56:48.000000000Z', NULL, 4242, 'x')`,
		`INSERT INTO runs (id, req_id, role, status, model, spec_version, dir, config_rev, started_at, usage)
			VALUES ('r0', 'R1', 'reviewer', 'ended', 'claude-sonnet-5-5', 1, 'd', 1, '2026-11-28T08:00:00.000000000Z', '{"cost_usd":0.5}')`,
	}
	r := model.Requirement{ID: "R1", Kind: model.KindFeature, Source: model.SourceOwner, Priority: "P1", SpecVersion: 1,
		Spec: model.Spec{Title: "add status"}, Branch: "b", Status: model.StatusSubmitted, Size: "m"}
	if err := state.InsertRequirement(context.Background(), db, r); err != nil {
		t.Fatal(err)
	}
	st := model.Step{ReqID: "R1", Type: model.StepBuild, State: model.StateRunning, Stage: model.StageCode}
	if err := state.InsertStep(context.Background(), db, clock.NewFake(tnow()), st); err != nil {
		t.Fatal(err)
	}
	for _, q := range stmts {
		if err := db.Write(context.Background(), func(tx *sql.Tx) error { _, err := tx.Exec(q); return err }); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
}

// TestStatusShowsDaemonState starts the real server on a real socket in
// FOREMAN_HOME/db and runs the real client against it; then it stops the
// daemon and checks that status reads the database read-only and says the
// daemon is down (D-095).
func TestStatusShowsDaemonState(t *testing.T) {
	// A short path: unix socket paths are limited to about 100 bytes.
	home, err := os.MkdirTemp("", "fm")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(home) })
	clk := clock.NewFake(tnow())
	ctx := context.Background()

	stores, err := sqlite.Open(ctx, filepath.Join(home, "db"), clk)
	if err != nil {
		t.Fatal(err)
	}
	seed(t, stores.Work)
	if err := os.WriteFile(server.HeartbeatFile(home), []byte(tnow().Add(-20*time.Second).Format(time.RFC3339)+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	ln, err := server.Listen(home)
	if err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(server.SocketPath(home))
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("socket mode: %v %v", info, err)
	}
	srvCtx, stop := context.WithCancel(ctx)
	done := make(chan error, 1)
	src := server.Source{Work: stores.Work, Clock: clk, Home: home, Loc: time.UTC,
		Startup: func() []string { return []string{"lock: ok"} }}
	go func() { done <- server.Serve(srvCtx, ln, src.Handler()) }()

	var up bytes.Buffer
	if err := Status(ctx, home, clk, time.UTC, nil, &up); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"daemon: up  last heartbeat 20s ago", "  lock: ok", "R1  P1  legacy (archived)  no step",
		"r1  coder  claude-sonnet-5-5  R1  elapsed 3m12s", "today  $0.50  (1 runs)"} {
		if !strings.Contains(up.String(), want) {
			t.Errorf("up: missing %q in:\n%s", want, up.String())
		}
	}

	stop()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if err := stores.Close(); err != nil {
		t.Fatal(err)
	}
	clk.Advance(10 * time.Minute) // the heartbeat is now stale

	var down bytes.Buffer
	if err := Status(ctx, home, clk, time.UTC, nil, &down); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"daemon: DOWN (not running)  last heartbeat 10m20s ago", "unavailable (daemon is not running)",
		"R1  P1  legacy (archived)", "today  $0.50"} {
		if !strings.Contains(down.String(), want) {
			t.Errorf("down: missing %q in:\n%s", want, down.String())
		}
	}
}

// test:status-render-shows-tools-line (D-537): the tool versions line is shown
// as the daemon wrote it, and nothing when there is none.
func TestStatusRenderShowsToolsLine(t *testing.T) {
	st := fixture()
	if got := Render(st, time.UTC); strings.Contains(got, "工具版本") {
		t.Fatalf("tools line without a value:\n%s", got)
	}
	st.Tools = "工具版本：已设 9/9 项，上次检测 2026-12-19 08:00，失败：go 1.27.6: network down"
	if got := Render(st, time.UTC); !strings.Contains(got, "\n"+st.Tools+"\n") {
		t.Errorf("status lacks the tools line:\n%s", got)
	}
}
