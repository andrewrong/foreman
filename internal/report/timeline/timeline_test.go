package timeline

import (
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
)

func at(sec int) time.Time {
	return time.Date(2026, 12, 2, 1, 0, 0, 0, time.UTC).Add(time.Duration(sec) * time.Second)
}

func tr(sec int, step, state, reason string) Rec {
	return Rec{At: at(sec), Event: "dispatch", Step: step, State: state, Reason: reason}
}

func sumSegs(t *testing.T, tl Timeline) map[string]time.Duration {
	t.Helper()
	var sum time.Duration
	kinds := map[string]time.Duration{}
	prev := tl.Start
	for _, s := range tl.Segs {
		if !s.Start.Equal(prev) {
			t.Fatalf("segment %v starts at %v, the one before ended at %v", s, s.Start, prev)
		}
		prev = s.End
		sum += s.End.Sub(s.Start)
		kinds[s.Kind] += s.End.Sub(s.Start)
	}
	if sum != tl.Total() || !prev.Equal(tl.End) {
		t.Fatalf("segments add up to %v, ends %v; total %v, end %v", sum, prev, tl.Total(), tl.End)
	}
	return kinds
}

// test:runs-time-sum-across-restart (D-186): the records of a requirement are
// in a rotated log file and in the current one with a restart between them (no
// record for 3 minutes); the segments still add up to the total and the
// minutes of the restart are a gap, not lost.
func TestRunsTimeSumAcrossRestart(t *testing.T) {
	rec := []Rec{
		{At: at(0), Event: "req_accepted"},
		tr(10, "R-1/S1", "running", ""),
		tr(100, "R-1/S1", "queued", ""), // the daemon stops here
		tr(280, "R-1/S1", "running", ""),
		tr(400, "R-1/S1", "done", ""),
	}
	runs := []Run{{Step: "R-1/S1", Role: "coder", Start: at(10), End: at(100)}, {Step: "R-1/S1", Role: "reviewer", Start: at(280), End: at(400)}}
	// whole seconds only: sub-second parts must not leave a remainder
	runs[0].End = runs[0].End.Add(700 * time.Millisecond)
	rec[1].At = rec[1].At.Add(300 * time.Millisecond)
	tl := Build(Input{Req: "R-1", Now: at(1000), Recs: rec, Runs: runs, Merged: true})
	kinds := sumSegs(t, tl)
	if tl.Total() != 400*time.Second {
		t.Errorf("total = %v, want 400s", tl.Total())
	}
	if kinds["编码"] != 90*time.Second || kinds["评审"] != 120*time.Second {
		t.Errorf("kinds = %v", kinds)
	}
	if kinds["排队"] != 180*time.Second {
		t.Errorf("the 180s the daemon was down while the step was queued: kinds = %v", kinds)
	}
	if tl.InProgress || tl.Accepted.IsZero() || tl.FirstRun != at(10) {
		t.Errorf("timeline = %+v", tl)
	}
}

// test:runs-time-wait-cause-changes (D-186): a queued step whose cause changes
// from a pause of dispatch to a busy lease shows both, each for its own time;
// a Run put back by a quota pause is the pause, not work.
func TestRunsTimeWaitCauseChanges(t *testing.T) {
	rec := []Rec{
		{At: at(0), Event: "req_accepted"},
		tr(5, "R-2/S1", "queued", ""),
		{At: at(5), Event: "wait_cause", Step: "R-2/S1", Kind: "queue", Cause: "halt"},
		{At: at(65), Event: "wait_cause", Step: "R-2/S1", Kind: "queue", Cause: "lease quota"},
		tr(125, "R-2/S1", "running", ""),
		{At: at(200), Event: "wait_cause", Step: "R-2/S1", Kind: "pause", Cause: "quota"},
		{At: at(500), Event: "wait_cause", Step: "R-2/S1", Kind: "pause"},
		tr(600, "R-2/S1", "done", ""),
	}
	runs := []Run{{Step: "R-2/S1", Role: "coder", Start: at(125), End: at(600)}}
	tl := Build(Input{Req: "R-2", Now: at(600), Recs: rec, Runs: runs, Merged: true})
	sumSegs(t, tl)
	var got []string
	for _, s := range tl.Segs {
		got = append(got, s.Kind+"|"+s.Reason+"|"+s.End.Sub(s.Start).String())
	}
	text := strings.Join(got, "\n")
	for _, w := range []string{"排队|排空或熔断，暂停派发（S1）|1m0s", "排队|lease quota（S1）|1m0s", "编码|S1|1m15s", "暂停|额度用尽，等待重置（S1）|5m0s", "编码|S1|1m40s"} {
		if !strings.Contains(text, w) {
			t.Errorf("missing %q in\n%s", w, text)
		}
	}
}

// test:runs-time-in-progress (D-186): a requirement that is not merged ends
// at the injected clock and says so.
func TestRunsTimeInProgress(t *testing.T) {
	clk := clock.NewFake(at(300))
	rec := []Rec{{At: at(0), Event: "req_accepted"}, tr(0, "R-3/S1", "waiting", "infra")}
	rec[1].Detail = "tick error: disk full"
	tl := Build(Input{Req: "R-3", Now: clk.Now(), Recs: rec})
	sumSegs(t, tl)
	if !tl.InProgress || tl.Total() != 300*time.Second {
		t.Fatalf("timeline = %+v", tl)
	}
	out := Render(tl, time.UTC)
	for _, w := range []string{"进行中，算到现在", "基础设施故障（S1）：tick error: disk full", "合并到上线：未知"} {
		if !strings.Contains(out, w) {
			t.Errorf("missing %q in\n%s", w, out)
		}
	}
	rec = append(rec, Rec{At: at(100), Event: "hold_change", Hold: "owner", Trigger: "rescue_ask"})
	tl = Build(Input{Req: "R-3", Now: clk.Now(), Recs: rec})
	sumSegs(t, tl)
	if k := sumSegs(t, tl); k["挂起"] != 200*time.Second {
		t.Errorf("hold from 100s to now: %v", k)
	}
}

// test:runs-time-old-requirement (D-186): a requirement from before the
// records (no accepted time, no PR time, no CI times) still gets a timeline
// that adds up, and the missing facts read "未记录" instead of a guess.
func TestRunsTimeOldRequirement(t *testing.T) {
	rec := []Rec{tr(0, "R-4/S1", "running", ""), tr(60, "R-4/S1", "waiting", "ci"), tr(400, "R-4/S1", "done", "")}
	runs := []Run{{Step: "R-4/S1", Role: "coder", Start: at(0), End: at(60)}, {Step: "R-4/S1", Role: "ci_watch", Start: at(60), End: at(400)}}
	tl := Build(Input{Req: "R-4", Now: at(999), Recs: rec, Runs: runs, Merged: true})
	k := sumSegs(t, tl)
	if k["CI 等待"] != 340*time.Second {
		t.Errorf("kinds = %v", k)
	}
	out := Render(tl, time.UTC)
	if !strings.Contains(out, "收下需求 未记录") || !strings.Contains(out, "PR 打开 未记录") || !strings.Contains(out, "未记录（排队与运行没有拆分）") {
		t.Errorf("output:\n%s", out)
	}

	// with the records, the same wait splits into PR, queue, run and the rest
	rec = append(rec, Rec{At: at(0), Event: "req_accepted"},
		Rec{At: at(70), Event: "pr_opened", Opened: at(70)},
		Rec{At: at(400), Event: "ci_timing", Created: at(100), Started: at(160), Ended: at(380)})
	tl = Build(Input{Req: "R-4", Now: at(999), Recs: rec, Runs: runs, Merged: true})
	k = sumSegs(t, tl)
	if k[KindPR] != 10*time.Second || k[KindCIQ] != 60*time.Second || k[KindCIR] != 220*time.Second || k[KindCI] != 50*time.Second {
		t.Errorf("kinds = %v", k)
	}
}

// test:runs-time-log-reader (D-186): only the lines of the asked requirement, and only
// transitions and the new records, come out of a log stream.
func TestRunsTimeLogReader(t *testing.T) {
	log := strings.Join([]string{
		`{"time":"2026-12-02T04:33:38.861305+08:00","msg":"x","req":"R-5","step":"R-5/S1","event":"dispatch","state":"running","stage":"code","reason":""}`,
		`{"time":"2026-12-02T04:33:39+08:00","msg":"x","req":"R-55","step":"R-55/S1","event":"dispatch","state":"running"}`,
		`{"time":"2026-12-02T04:33:40+08:00","msg":"run start: coder","req":"R-5","step":"R-5/S1","role":"coder"}`,
		`{"time":"2026-12-02T04:33:41+08:00","msg":"w","req":"R-5","step":"R-5/S1","event":"wait_cause","kind":"queue","cause":"halt"}`,
		`not json "req":"R-5"`,
	}, "\n")
	recs, err := ReadLog(strings.NewReader(log), "R-5")
	if err != nil || len(recs) != 2 {
		t.Fatalf("recs = %+v, err %v", recs, err)
	}
	if recs[0].State != "running" || recs[1].Cause != "halt" || recs[0].At.UTC().Hour() != 20 {
		t.Errorf("recs = %+v", recs)
	}
}
