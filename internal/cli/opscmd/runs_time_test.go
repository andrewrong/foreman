package opscmd_test

import (
	"bytes"
	"context"
	"database/sql"
	"github.com/andrewrong/foreman/internal/cli/opscmd"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/pipeline/state"
	"github.com/andrewrong/foreman/internal/spec/model"
	"github.com/andrewrong/foreman/internal/store/sqlite"
	"github.com/andrewrong/foreman/internal/testkit"
)

// test:runs-time-command (D-186): the whole path with the real parts. A real
// Engine submits an m-size requirement and logs its acceptance and the replan
// hold into the rotated and the current log file of the home (a daemon restart
// between them); the planner Run in work.db gets times; `foreman runs time`
// reads both, read-only, and prints the Chinese timeline whose rows add up to
// the total, with the unknown merge-to-live line.
func TestRunsTimeCommand(t *testing.T) {
	home := t.TempDir()
	clk := clock.NewFake(time.Date(2026, 12, 2, 1, 0, 0, 0, time.UTC))
	st, err := sqlite.Open(context.Background(), filepath.Join(home, "db"), clk)
	if err != nil {
		t.Fatal(err)
	}
	logs := filepath.Join(home, "logs")
	testkit.Mkdir(t, logs)
	rotated, err := os.Create(filepath.Join(logs, "foremand-2026-12-02T01-00-30.000.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	eng := state.NewEngine(clk, state.Config{})
	lg := slog.New(slog.NewJSONHandler(rotated, &slog.HandlerOptions{ReplaceAttr: func(_ []string, a slog.Attr) slog.Attr {
		if a.Key == slog.TimeKey {
			a.Value = slog.TimeValue(clk.Now())
		}
		return a
	}}))
	eng.SetLog(lg)
	req := model.Requirement{ID: "R-t-1", Kind: model.KindFeature, Source: model.SourceOwner, Priority: model.P2, SpecVersion: 1,
		Spec: model.Spec{Title: "t", Goal: "g", Change: []string{"c"},
			Outcome: []model.Acceptance{{ID: "A1", EARS: "e", Verify: model.VerifyTest, VerifyDetail: "d", SandboxOK: true}}},
		Branch: "foreman/R-t-1", Hold: model.HoldNone, Status: model.StatusSubmitted, Size: model.SizeM}
	if err := eng.SubmitRequirement(context.Background(), st.Work, req, nil); err != nil {
		t.Fatal(err)
	}
	// Records of the retired legacy flow stay readable in old logs (D-269): no
	// code writes a hold_change record any more, so the log gets one by hand.
	lg.Info("hold changed", "req", "R-t-1", "event", "hold_change", "to", "replan", "trigger", "rescue_replan")
	if err := rotated.Close(); err != nil {
		t.Fatal(err)
	}
	clk.Advance(5 * time.Minute) // the daemon is restarted; the planner starts 40s after the acceptance
	start, end := clk.Now().Add(-4*time.Minute-20*time.Second), clk.Now()
	err = st.Work.Write(context.Background(), func(tx *sql.Tx) error {
		_, err := tx.Exec(`INSERT INTO runs (id, req_id, role, status, model, spec_version, snapshot_id, harness, dir, config_rev, reserved, started_at, ended_at)
			VALUES ('r1', 'R-t-1', 'planner', 'ended', 'opus', 1, 'snap', 'claude', 'runs/r1', 1, '[]', ?, ?)`,
			start.UTC().Format("2006-01-02T15:04:05.000000000Z"), end.UTC().Format("2006-01-02T15:04:05.000000000Z"))
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}

	var out, errb bytes.Buffer
	if code := opscmd.RunsTimeAt(home, "R-t-1", clk.Now().Add(2*time.Minute), time.UTC, &out, &errb); code != 0 {
		t.Fatalf("code %d, stderr %q", code, errb.String())
	}
	got := out.String()
	for _, w := range []string{"需求 R-t-1 的时间去向", "进行中，算到现在", "总计 7m00s", "收下需求 12-02 01:00:00；首个 Run 开始 12-02 01:00:40（收下到开跑 40s）",
		"挂起", "hold=replan", "规划", "合并到上线：未知"} {
		if !strings.Contains(got, w) {
			t.Errorf("missing %q in\n%s", w, got)
		}
	}
	if !strings.Contains(got, "100.0%") {
		t.Errorf("no totals in\n%s", got)
	}

	out.Reset()
	t.Setenv("FOREMAN_HOME", home)
	if code := run([]string{"runs", "time", "R-missing"}, &out, &errb); code != 1 {
		t.Errorf("unknown requirement: code %d, want 1", code)
	}
	if code := run([]string{"runs", "time"}, &out, &errb); code != 2 {
		t.Errorf("without a requirement: code %d, want 2", code)
	}
}
