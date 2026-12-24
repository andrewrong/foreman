package failure

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/pipeline/onboard"
	stagecheck "github.com/andrewrong/foreman/internal/stage/check"
)

// OnRecord runs after every recorded verdict, passed or failed, and sees it
// through Last (D-546).
// test:health-on-record-after-verdict (D-546)
func TestHealthOnRecordAfterVerdict(t *testing.T) {
	t.Parallel()
	r := newPreflightRig(t)
	var seen []bool
	r.h.OnRecord = func(_ context.Context, rec HealthRecord) {
		last := r.h.Last()
		if last == nil || last.Head != rec.Head {
			t.Errorf("record not visible in OnRecord: %v", last)
		}
		seen = append(seen, rec.OK)
	}
	r.tick()
	r.verdict = stagecheck.Health{Command: []string{"go", "test"}, LogTail: "FAIL"}
	r.head = "bbbbbbbbbbbb"
	r.clk.Advance(48 * time.Hour) // a passing record is not rechecked within HealthEvery
	r.tick()
	if len(seen) != 2 || !seen[0] || seen[1] {
		t.Errorf("OnRecord calls (ok flags) = %v, want one for the pass then one for the failure", seen)
	}
}

// A command killed by the system (exit 137/143/247, -9) is not "the project's
// own tests failed": the line names the command and says it was killed. The
// classification is unchanged: the project stays open (D-546).
// test:preflight-line-names-killed-command (D-546)
func TestPreflightLineNamesKilledCommand(t *testing.T) {
	t.Parallel()
	for _, code := range []string{"137", "143", "247", "-9"} {
		r := newPreflightRig(t)
		r.verdict = stagecheck.Health{Command: []string{"uv", "run", "--frozen", "ruff", "check", "."},
			LogTail: "command: uv run --frozen ruff check . (exit " + code + ")\nKilled\n"}
		r.tick()
		got := strings.Join(r.h.PreflightLines(), "\n")
		if !strings.Contains(got, "uv run --frozen ruff check .") || !strings.Contains(got, "被系统杀掉") || strings.Contains(got, "项目自己的测试未通过") {
			t.Errorf("exit %s: %q", code, got)
		}
		if !r.h.Open() {
			t.Errorf("exit %s: the display change closed the code gate", code)
		}
	}
	r := newPreflightRig(t)
	r.verdict = stagecheck.Health{Command: []string{"go", "test"}, LogTail: "command: go test (exit 1)\n--- FAIL: TestX\n"}
	r.tick()
	if got := strings.Join(r.h.PreflightLines(), "\n"); !strings.Contains(got, "项目自己的测试未通过") || strings.Contains(got, "杀掉") {
		t.Errorf("an ordinary test failure: %q", got)
	}
}

// A health record is applied to the derived self-check at once, and a failed
// check that already told the main window does not get a second note for the
// derived S2 (D-546). It runs the real Health, preflight note, Onboarding and
// stall scan; only the L0 run and the repository facts are scripted.
// test:health-record-refreshes-self-check-without-second-note (D-546)
func TestHealthRecordRefreshesSelfCheckWithoutSecondNote(t *testing.T) {
	ctx := context.Background()
	r := newPreflightRig(t)
	ob := &onboard.Onboarding{DB: r.st.Global, Clock: r.clk}
	tgt := onboard.ObTarget{Project: "p", Langs: func(context.Context, bool) (onboard.LangFacts, error) {
		f := onboard.LangFacts{}
		if rec := r.h.Last(); rec != nil {
			f.Hygiene = rec.Hygiene()
		}
		return f, nil
	}}
	r.h.OnRecord = func(ctx context.Context, rec HealthRecord) { // the daemon's wiring
		ob.NoteHygiene("p", rec.Hygiene())
		ob.CheckDue(ctx, []string{"p"}, 1, func(string) { _, _ = ob.Check(ctx, tgt) })
	}
	if _, err := ob.Check(ctx, tgt); err != nil { // start: no record yet
		t.Fatal(err)
	}
	s2 := func() string { it, _ := ob.Item("p", "S2"); return it.Status }
	if s2() != onboard.ObUnchecked {
		t.Fatalf("S2 without a record = %q", s2())
	}
	r.tick() // the project passes
	if s2() != onboard.ObPass {
		t.Fatalf("S2 right after a passing record = %q, want pass", s2())
	}
	sr := newStallRig(t)
	sr.s.Unchecked = func(context.Context) map[string]string { return ob.Unsettled() }
	// An environment failure whose output also names a sandbox-write failure.
	r.verdict = stagecheck.Health{Env: true, Command: []string{"go", "test", "./..."},
		LogTail: "--- FAIL: TestWrites (0.00s)\n    open /etc/x: operation not permitted\nFAIL\nFAIL\texample.test/a\t0.1s\n"}
	r.head = "bbbbbbbbbbbb"
	r.clk.Advance(48 * time.Hour)
	r.tick()
	if n := len(r.rows(`SELECT text FROM main_notes`)); n != 1 {
		t.Fatalf("%d health notes to main, want 1", n)
	}
	if s2() != onboard.ObFail {
		t.Fatalf("precondition: the derived S2 after the failed record = %q, want fail", s2())
	}
	sr.s.Tick(ctx)
	sr.clk.Advance(3 * time.Hour)
	sr.s.Tick(ctx)
	if len(sr.mainTxt) != 0 {
		t.Errorf("a second note for the derived S2: %q", sr.mainTxt)
	}
}
