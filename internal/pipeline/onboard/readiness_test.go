package onboard

import (
	"context"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/spec/model"
)

func tsFiles() map[string]string {
	return map[string]string{"package.json": "{}", "a.ts": "", "mise.toml": "x", "package-lock.json": "{}"}
}

// The pre-work stall note says the project's requirements will not start, so it
// lists a project only when dispatch is really blocked: an item that is merely
// unchecked blocks nothing (Served stays true) and is not listed (D-546).
// test:onboarding-unsettled-matches-dispatch-gate (D-546)
func TestOnboardingUnsettledMatchesDispatchGate(t *testing.T) {
	ctx := context.Background()
	o := admissionDB(t, clock.NewFake(time.Unix(1_800_000_000, 0)))
	h1 := model.Hygiene{Known: true, Items: []model.HygieneItem{{Class: "H1", Pkg: "p", Test: "TestX", Hint: "use TMPDIR"}}}
	for project, hy := range map[string]model.Hygiene{"unchecked": {}, "failing": h1, "clean": {Known: true, OK: true}} {
		if _, err := o.Check(ctx, admissionTarget(t, admissionProbe(treeOf(tsFiles()), hy), project)); err != nil {
			t.Fatal(err)
		}
	}
	if !o.Served("unchecked") {
		t.Fatal("precondition: an unchecked S2 does not block dispatch")
	}
	if o.Served("failing") {
		t.Fatal("precondition: a failed S2 of a new project blocks dispatch")
	}
	got := o.Unsettled()
	if d, ok := got["unchecked"]; ok {
		t.Errorf("a project whose dispatch is not blocked is listed: %q", d)
	}
	if _, ok := got["failing"]; !ok {
		t.Errorf("a project whose dispatch is blocked is not listed: %v", got)
	}
	if _, ok := got["clean"]; ok {
		t.Errorf("a passing project is listed: %v", got)
	}
}

// A not-met S2 whose cause is an environment failure of the health check was
// already told to the main window by the preflight note: it still blocks, but
// is not listed again for a second note (D-546).
// test:onboarding-unsettled-skips-reported-cause (D-546)
func TestOnboardingUnsettledSkipsReportedCause(t *testing.T) {
	ctx := context.Background()
	o := admissionDB(t, clock.NewFake(time.Unix(1_800_000_000, 0)))
	hy := model.Hygiene{Known: true, Env: true, Items: []model.HygieneItem{{Class: "H2", Pkg: "p", Test: "TestNet", Hint: "no network"}}}
	if _, err := o.Check(ctx, admissionTarget(t, admissionProbe(treeOf(tsFiles()), hy), "envfail")); err != nil {
		t.Fatal(err)
	}
	if o.Served("envfail") {
		t.Fatal("precondition: the S2 failure still blocks dispatch")
	}
	if got := o.Unsettled(); len(got) != 0 {
		t.Errorf("a cause already reported to main is listed again: %v", got)
	}
}

// What the last health record said is applied at once: Invalidate makes the
// project due, the pass that runs it clears the mark, and a mark set while a
// check is running is not lost (D-546).
// test:onboarding-invalidate-rechecks-at-once (D-546)
func TestOnboardingInvalidateRechecksAtOnce(t *testing.T) {
	ctx := context.Background()
	clk := clock.NewFake(time.Unix(1_800_000_000, 0))
	o := admissionDB(t, clk)
	hy := model.Hygiene{}
	probe := admissionProbe(treeOf(tsFiles()), hy)
	tgt := admissionTarget(t, probe, "p")
	tgt.Langs = func(ctx context.Context, base bool) (LangFacts, error) {
		probe.Hygiene = func() model.Hygiene { return hy }
		return probe.Facts(ctx, base)
	}
	if _, err := o.Check(ctx, tgt); err != nil {
		t.Fatal(err)
	}
	if o.Due("p", clk.Now()) {
		t.Fatal("a fresh check is due again at once")
	}
	if r, _ := o.Item("p", "S2"); r.Status != ObUnchecked {
		t.Fatalf("S2 before the record = %q", r.Status)
	}
	hy = model.Hygiene{Known: true, OK: true} // the health record lands
	o.Invalidate("p")
	if !o.Due("p", clk.Now()) {
		t.Fatal("an invalidated project is not due")
	}
	ran := 0
	o.CheckDue(ctx, []string{"p"}, 1, func(string) { ran++; _, _ = o.Check(ctx, tgt) })
	if ran != 1 {
		t.Fatalf("the pass ran the check %d times", ran)
	}
	if r, _ := o.Item("p", "S2"); r.Status != ObPass {
		t.Errorf("S2 after the record = %q: %s", r.Status, r.Detail)
	}
	if o.Due("p", clk.Now()) {
		t.Error("the mark was not cleared by the check that applied it")
	}
	// A record that lands while a check runs may be missed by it: still due after.
	tgt.Langs = func(ctx context.Context, base bool) (LangFacts, error) {
		o.Invalidate("p")
		return probe.Facts(ctx, base)
	}
	if _, err := o.Check(ctx, tgt); err != nil {
		t.Fatal(err)
	}
	if !o.Due("p", clk.Now()) {
		t.Error("a mark set during a check was cleared by it")
	}
}

// A health record that leaves S2 as it was does not make the project due; one
// that changes it does, which keeps the recheck (and its GitHub reads) to the
// cases that matter (D-546).
// test:onboarding-note-hygiene-only-on-change (D-546)
func TestOnboardingNoteHygieneOnlyOnChange(t *testing.T) {
	ctx := context.Background()
	clk := clock.NewFake(time.Unix(1_800_000_000, 0))
	o := admissionDB(t, clk)
	if _, err := o.Check(ctx, admissionTarget(t, admissionProbe(treeOf(tsFiles()), model.Hygiene{}), "p")); err != nil {
		t.Fatal(err)
	}
	o.NoteHygiene("p", model.Hygiene{Known: true}) // a failure that is not the sandbox's: S2 stays unchecked
	if o.Due("p", clk.Now()) {
		t.Error("a record that leaves S2 unchecked made the project due")
	}
	o.NoteHygiene("p", model.Hygiene{Known: true, OK: true})
	if !o.Due("p", clk.Now()) {
		t.Error("a passing record did not make the project due")
	}
}
