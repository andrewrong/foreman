package timeline

import (
	"context"
	"database/sql"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/pipeline/state"
	"github.com/andrewrong/foreman/internal/spec/model"
	"github.com/andrewrong/foreman/internal/store/sqlite"
)

func kindsOf(tl Timeline) map[string]string {
	m := map[string]string{}
	for _, s := range tl.Segs {
		m[s.Kind] += s.Reason + ";"
	}
	return m
}

// test:runs-time-hold-reason (D-541): the minutes a requirement waited on an
// ask are their own kind and name the ask; time nobody recorded stays a gap
// whose text does not blame the scheduler.
func TestRunsTimeHoldReason(t *testing.T) {
	in := Input{Req: "R-1", Now: at(700), Recs: []Rec{{At: at(0), Event: "req_accepted"}},
		Runs:  []Run{{Step: "R-1/S1", Role: "coder", Start: at(10), End: at(100)}},
		Holds: []Hold{{Start: at(100), End: at(400), Reason: "询问 Q-p-7（H5，hold_review）"}}}
	tl := Build(in)
	kinds := sumSegs(t, tl)
	if kinds[KindHold] != 300*time.Second {
		t.Fatalf("hold = %v, want 300s: %+v", kinds, tl.Segs)
	}
	if !strings.Contains(kindsOf(tl)[KindHold], "Q-p-7") {
		t.Errorf("hold reason lacks the ask: %v", kindsOf(tl))
	}
	gap := kindsOf(tl)[KindGap]
	if gap == "" || strings.Contains(gap, "调度") {
		t.Errorf("gap text blames a cause: %q", gap)
	}
}

// test:runs-time-check-split (D-541): a check Run is queue time until it ran,
// run time after; a Run from before the column existed says the split is unknown.
func TestRunsTimeCheckSplit(t *testing.T) {
	in := Input{Req: "R-1", Now: at(700), Merged: true, Recs: []Rec{{At: at(0), Event: "req_accepted"}},
		Runs: []Run{
			{Step: "R-1/S1", Role: "check", Start: at(10), Running: at(250), End: at(300)},
			{Step: "R-1/S2", Role: "check", Start: at(300), End: at(400)},
		}}
	tl := Build(in)
	kinds := sumSegs(t, tl)
	if kinds[KindCheckQ] != 240*time.Second || kinds["检查"] != 150*time.Second {
		t.Fatalf("kinds = %v: %+v", kinds, tl.Segs)
	}
	if k := kindsOf(tl); !strings.Contains(k["检查"], "排队与运行未拆分") {
		t.Errorf("old run does not say the split is unknown: %v", k)
	}
}

// textFromRows opens a fresh sqlite home, stores requirement R-1, runs the given
// SQL, closes the stores and returns the `runs time` text as the command prints it.
func textFromRows(t *testing.T, queries ...string) string {
	t.Helper()
	ctx := context.Background()
	home := t.TempDir()
	clk := clock.NewFake(time.Date(2026, 12, 2, 1, 0, 0, 0, time.UTC))
	st, err := sqlite.Open(ctx, home+"/db", clk)
	if err != nil {
		t.Fatal(err)
	}
	if err := state.InsertRequirement(ctx, st.Work, model.Requirement{ID: "R-1", Kind: model.KindFeature, Source: model.SourceOwner, Priority: model.P2, SpecVersion: 1,
		Branch: "b", Hold: model.HoldNone, Status: model.StatusSubmitted, Size: model.SizeS, Flow: model.FlowBlueprint,
		Spec: model.Spec{Title: "t", Goal: "g", Change: []string{"c"},
			Outcome: []model.Acceptance{{ID: "A1", EARS: "e", Verify: model.VerifyTest, VerifyDetail: "d", SandboxOK: true}}}}); err != nil {
		t.Fatal(err)
	}
	for _, q := range queries {
		if err := st.Work.Write(ctx, func(tx *sql.Tx) error { _, err := tx.ExecContext(ctx, q); return err }); err != nil {
			t.Fatalf("%v: %s", err, q)
		}
	}
	st.Close()
	got, err := Text(ctx, home, "R-1", at(600), time.UTC)
	if err != nil {
		t.Fatal(err)
	}
	return got
}

// test:runs-time-truth-command (D-541): from the stores on disk through the
// command text: the hold ask and the pending -> running moment come from the
// rows the daemon wrote.
func TestRunsTimeTruthCommand(t *testing.T) {
	f := func(s int) string { return at(s).Format(time.RFC3339Nano) }
	got := textFromRows(t,
		`INSERT INTO runs(id, req_id, step_id, role, status, spec_version, dir, config_rev, started_at, running_at, ended_at)
		 VALUES ('r1', 'R-1', NULL, 'check', 'ended', 1, 'd', 1, '`+f(10)+`', '`+f(250)+`', '`+f(300)+`')`,
		`INSERT INTO asks(id, req_id, h_item, subject, what, changes, checked, options, recommended, status, sent_at, deadline, closed_at)
		 VALUES ('Q-p-7', 'R-1', 'H5', 'R-1', 'w', 'c', '蓝图状态机 hold_review', '["a","b"]', 'a', 'answered', '`+f(300)+`', '`+f(900)+`', '`+f(500)+`')`,
	)
	for _, want := range []string{"检查排队", "Q-p-7", "hold_review"} {
		if !strings.Contains(got, want) {
			t.Errorf("output lacks %q:\n%s", want, got)
		}
	}
}

// test:runs-time-cmd-times (D-541 3): from the rows on disk through the command text: each
// check Run lists its slowest five commands, slowest first, with start offset, wall time and
// exit; a Run recorded before the column existed says so instead of showing nothing.
func TestRunsTimeCmdTimes(t *testing.T) {
	times := `[{"p":"l0","l":"go vet ./...","s":0,"d":4000,"x":0},{"p":"l0","l":"go test ./internal/aaa","s":4000,"d":125000,"x":1},` +
		`{"p":"l0","l":"golangci-lint run","s":129000,"d":61000,"x":0},{"p":"acceptance","l":"sh -c go test -run TestX","s":190000,"d":9000,"x":0},` +
		`{"p":"l0","l":"gofmt -l .","s":199000,"d":1000,"x":0},{"p":"l0","l":"go build ./...","s":200000,"d":30000,"x":0},{"p":"l0","l":"go mod tidy","s":230000,"d":2000,"x":0}]`
	f := func(s int) string { return at(s).Format(time.RFC3339Nano) }
	got := textFromRows(t,
		`INSERT INTO runs(id, req_id, step_id, role, status, spec_version, dir, config_rev, started_at, running_at, ended_at, cmd_times)
		 VALUES ('r1', 'R-1', NULL, 'check', 'ended', 1, 'd', 1, '`+f(10)+`', '`+f(20)+`', '`+f(260)+`', '`+times+`')`,
		`INSERT INTO runs(id, req_id, step_id, role, status, spec_version, dir, config_rev, started_at, ended_at)
		 VALUES ('r0', 'R-1', NULL, 'check', 'ended', 1, 'd', 1, '`+f(300)+`', '`+f(400)+`')`,
	)
	order := []string{"go test ./internal/aaa", "golangci-lint run", "go build ./...", "sh -c go test -run TestX", "go vet ./..."}
	last := -1
	for _, w := range order {
		i := strings.Index(got, w)
		if i < 0 || i < last {
			t.Fatalf("slowest five not listed slowest first, %q misplaced:\n%s", w, got)
		}
		last = i
	}
	for _, w := range []string{"2m05s", "退出 1", "gofmt -l .", "go mod tidy"} {
		if (w == "gofmt -l ." || w == "go mod tidy") == strings.Contains(got, w) {
			t.Errorf("%q wrongly present or absent (only the slowest five show):\n%s", w, got)
		}
	}
	if !strings.Contains(got, "旧记录没有存命令耗时") {
		t.Errorf("a Run without stored times does not say so:\n%s", got)
	}
}

// test:runs-time-cost-and-cpu (D-641): runs time sums Runs, wall time, cost and CPU per stage, splits the check
// commands by category, and says 未记录 where nothing was measured.
func TestRunsTimeCostAndCpu(t *testing.T) {
	check := `{"cmds":[{"p":"replay","k":"test","l":"go test -run TestX","s":0,"d":9000,"c":31000,"x":1}],` +
		`"totals":[{"p":"acceptance","k":"test","n":2,"d":20000,"c":40000},{"p":"l0","k":"install","n":1,"d":5000,"c":2000},` +
		`{"p":"l0","k":"lint","n":3,"d":6000,"c":12000},{"p":"l0","k":"test","n":14,"d":125000,"c":310000},{"p":"replay","k":"test","n":1,"d":9000,"c":31000}]}`
	f := func(s int) string { return at(s).Format(time.RFC3339Nano) }
	row := func(id, role string, from, to int, usage, times string) string {
		return `INSERT INTO runs(id, req_id, role, status, spec_version, dir, config_rev, started_at, ended_at, usage, cmd_times) VALUES ('` +
			id + `', 'R-1', '` + role + `', 'ended', 1, 'd', 1, '` + f(from) + `', '` + f(to) + `', nullif('` + usage + `', ''), nullif('` + times + `', ''))`
	}
	got := textFromRows(t,
		row("c1", "coder", 10, 70, `{"cost_usd":1.25}`, `{"cpu_ms":90000}`),
		row("c2", "coder", 80, 140, `{"cost_usd":0.5}`, ""),
		row("r1", "reviewer", 150, 180, "", ""),
		row("k1", "check", 190, 400, "", check),
		row("k0", "check", 410, 440, "", ""),
	)
	for _, w := range []string{
		"编码          2  2m00s     $1.75      1m30s（1 次未记录）",
		"评审          1  30s       未记录     未记录",
		"检查          2  4m00s     -          6m35s（1 次未记录）",
		"测试 L0        14 条  2m05s / 5m10s",
		"测试 验收       2 条  20s / 40s",
		"测试 红绿重放   1 条  9s / 31s",
		"静态检查        3 条  6s / 12s",
		"安装依赖        1 条  5s / 2s",
		"CPU 31s",
		"可能偏低",
	} {
		if !strings.Contains(got, w) {
			t.Errorf("missing %q in:\n%s", w, got)
		}
	}
}
