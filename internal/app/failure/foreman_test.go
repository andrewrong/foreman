package failure

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/pipeline/state"
	"github.com/andrewrong/foreman/internal/spec/model"
	"github.com/andrewrong/foreman/internal/store/sqlite"
)

type heldRig struct {
	t   *testing.T
	ctx context.Context
	clk *clock.Fake
	db  *sqlite.DB
	eng *state.Engine
	log *IssueLog
}

func newHeldRig(t *testing.T) *heldRig {
	t.Helper()
	clk := clock.NewFake(time.Date(2026, 11, 30, 9, 0, 0, 0, time.UTC))
	dir := t.TempDir()
	s, err := sqlite.Open(context.Background(), dir, clk)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	if err := os.MkdirAll(filepath.Join(dir, "db"), 0o700); err != nil {
		t.Fatal(err)
	}
	return &heldRig{t: t, ctx: context.Background(), clk: clk, db: s.Work, eng: state.NewEngine(clk, state.Config{}), log: NewIssueLog(dir, clk)}
}

// hold makes a requirement with a running coder step and has the session
// declare a foreman defect; it returns the step id.
func (r *heldRig) hold(req, reason string) string {
	r.t.Helper()
	err := state.InsertRequirement(r.ctx, r.db, model.Requirement{ID: req, Kind: model.KindFeature, Source: model.SourceOwner,
		Priority: model.P2, SpecVersion: 1, Branch: "foreman/" + req, Hold: model.HoldNone, Status: model.StatusSubmitted, Size: model.SizeS,
		Spec: model.Spec{Title: "t", Goal: "g", Change: []string{"c"},
			Outcome: []model.Acceptance{{ID: "A1", EARS: "e", Verify: model.VerifyTest, VerifyDetail: "d", SandboxOK: true}}}})
	if err != nil {
		r.t.Fatal(err)
	}
	if err := state.InsertStep(r.ctx, r.db, r.clk, model.Step{ReqID: req, Type: model.StepBuild, Goal: "g", Acceptance: []string{"A1"},
		Touches: []string{"pipeline"}, State: model.StateRunning, Stage: model.StageCode}); err != nil {
		r.t.Fatal(err)
	}
	step := req + "/S1"
	r.defect(step, reason)
	return step
}

// redo dispatches the released step again, so that it runs once more.
func (r *heldRig) redo(step string) {
	r.t.Helper()
	if _, err := r.eng.Transition(r.ctx, r.db, step, state.Event{Name: "dispatch", Deps: "done", Lease: "ok", Budget: "ok"}); err != nil {
		r.t.Fatal(err)
	}
}

func (r *heldRig) defect(step, reason string) {
	r.t.Helper()
	ev := state.Event{Name: "foreman_defect", Defect: &model.ForemanDefect{Reason: reason, Evidence: "log: " + reason}}
	if _, err := r.eng.Transition(r.ctx, r.db, step, ev); err != nil {
		r.t.Fatal(err)
	}
}

func (r *heldRig) holdOf(req string) string {
	r.t.Helper()
	held, err := HeldRequirements(r.ctx, r.db)
	if err != nil {
		r.t.Fatal(err)
	}
	for _, h := range held {
		if h.ReqID == req {
			return "foreman"
		}
	}
	return "other"
}

// D-138 2: when a foremand version other than the last one starts, every
// hold=foreman requirement is resumed once; the same version starting again
// resumes nothing, and the next version resumes what was held again.
func TestForemanHoldResumesOncePerVersion(t *testing.T) {
	r := newHeldRig(t)
	step := r.hold("R-demo-1", "CI reads a PR body line foreman does not write")
	r.hold("R-demo-2", "sandbox denies the cache directory")

	resumed, err := ResumeForemanHolds(r.ctx, r.db, r.eng, "v1")
	if err != nil || len(resumed) != 2 {
		t.Fatalf("v1 resumed %v, %v; want both requirements", resumed, err)
	}
	if got := r.holdOf("R-demo-1"); got != "other" {
		t.Fatalf("R-demo-1 is still held after the resume")
	}
	// held again under the same version: a restart of v1 leaves it held
	r.redo(step)
	r.defect(step, "CI reads a PR body line foreman does not write")
	if again, err := ResumeForemanHolds(r.ctx, r.db, r.eng, "v1"); err != nil || len(again) != 0 {
		t.Fatalf("v1 again resumed %v, %v; want nothing", again, err)
	}
	if got := r.holdOf("R-demo-1"); got != "foreman" {
		t.Fatalf("R-demo-1 left the hold without a new version")
	}
	if next, err := ResumeForemanHolds(r.ctx, r.db, r.eng, "v2"); err != nil || len(next) != 1 || next[0] != "R-demo-1" {
		t.Fatalf("v2 resumed %v, %v; want R-demo-1", next, err)
	}
	if held, _ := HeldRequirements(r.ctx, r.db); len(held) != 0 {
		t.Errorf("still held after v2: %v", held)
	}
}

// D-138 2: a held requirement is entered once in the foreman issue log per
// hold and listed in foreman status for as long as it is held.
func TestForemanHoldIsLoggedAndListed(t *testing.T) {
	r := newHeldRig(t)
	step := r.hold("R-demo-3", "CI reads a PR body line foreman does not write")
	for i := 0; i < 2; i++ {
		RecordForemanHolds(r.ctx, r.db, r.log)
	}
	var entries []IssueEntry
	for _, e := range r.log.Entries() {
		if e.Class == ClassForeman {
			entries = append(entries, e)
		}
	}
	if len(entries) != 1 || entries[0].Where != "R-demo-3" || !strings.Contains(entries[0].Reason, "PR body line") || entries[0].Command != "R-demo-3#1" {
		t.Fatalf("issue log entries = %+v, want one for the hold", entries)
	}
	lines := strings.Join(HeldLines(r.ctx, r.db), "\n")
	if !strings.Contains(lines, "R-demo-3") || !strings.Contains(lines, "PR body line") {
		t.Errorf("status lines do not list the held requirement:\n%s", lines)
	}
	// resumed and held again: a second hold is a second entry
	if _, err := ResumeForemanHolds(r.ctx, r.db, r.eng, "v9"); err != nil {
		t.Fatal(err)
	}
	if HeldLines(r.ctx, r.db) != nil {
		t.Error("a resumed requirement is still listed")
	}
	r.redo(step)
	r.defect(step, "CI reads a PR body line foreman does not write")
	RecordForemanHolds(r.ctx, r.db, r.log)
	n := 0
	for _, e := range r.log.Entries() {
		if e.Class == ClassForeman {
			n++
		}
	}
	if n != 2 {
		t.Errorf("%d foreman entries after the second hold, want 2", n)
	}
}
