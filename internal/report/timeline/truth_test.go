package timeline

import (
	"context"
	"database/sql"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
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

// test:runs-time-truth-command (D-541): from the stores on disk through the
// command text: the hold ask and the pending -> running moment come from the
// rows the daemon wrote.
func TestRunsTimeTruthCommand(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	clk := clock.NewFake(time.Date(2026, 12, 2, 1, 0, 0, 0, time.UTC))
	st, err := sqlite.Open(ctx, home+"/db", clk)
	if err != nil {
		t.Fatal(err)
	}
	f := func(s int) string { return at(s).Format(time.RFC3339Nano) }
	for _, q := range []string{
		`INSERT INTO requirements(id, kind, source, priority, spec_version, spec, branch, size, bp) VALUES ('R-1', 'feature', 'owner', 'P2', 1, '{}', 'b', 's', '{}')`,
		`INSERT INTO runs(id, req_id, step_id, role, status, spec_version, dir, config_rev, started_at, running_at, ended_at)
		 VALUES ('r1', 'R-1', NULL, 'check', 'ended', 1, 'd', 1, '` + f(10) + `', '` + f(250) + `', '` + f(300) + `')`,
		`INSERT INTO asks(id, req_id, h_item, subject, what, changes, checked, options, recommended, status, sent_at, deadline, closed_at)
		 VALUES ('Q-p-7', 'R-1', 'H5', 'R-1', 'w', 'c', '蓝图状态机 hold_review', '["a","b"]', 'a', 'answered', '` + f(300) + `', '` + f(900) + `', '` + f(500) + `')`,
	} {
		if err := st.Work.Write(ctx, func(tx *sql.Tx) error { _, err := tx.ExecContext(ctx, q); return err }); err != nil {
			t.Fatalf("%v: %s", err, q)
		}
	}
	st.Close()
	got, err := Text(ctx, home, "R-1", at(600), time.UTC)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"检查排队", "Q-p-7", "hold_review"} {
		if !strings.Contains(got, want) {
			t.Errorf("output lacks %q:\n%s", want, got)
		}
	}
}
