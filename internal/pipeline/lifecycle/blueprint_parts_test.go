package lifecycle

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/andrewrong/foreman/internal/pipeline/state/blueprint"
	"github.com/andrewrong/foreman/internal/spec/model"
)

func bundleSpec(t *testing.T) string {
	t.Helper()
	part := func(title string) model.Spec {
		return model.Spec{Title: title, Goal: "g " + title, Change: []string{"c " + title},
			Outcome: []model.Acceptance{{ID: "A1", EARS: "e " + title, Verify: model.VerifyTest, VerifyDetail: "d", SandboxOK: true}}}
	}
	top := part("part one")
	top.Parts = []model.Spec{part("part one"), part("part two"), part("part three")}
	b, err := json.Marshal(top)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// Approving a part that is not the last starts the next one in the same
// transaction: the machine is queued for a part session and the requirement's
// spec top level is the next part's, so every reader of the spec (the coder
// brief, the reviewer) sees the part being built (D-593).
func TestBundleApprovalSwapsTheSpecToTheNextPart(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	e := newBPEnv(t)
	e.req("R-b-1", bundleSpec(t))
	m := blueprint.New()
	m.State, m.Branch, m.PartsTotal, m.SessionIDs = blueprint.Reviewing, "foreman/R-b-1", 3, []string{"R-b-1-s1"}
	e.seed("R-b-1", m)
	if _, err := e.bp.Apply(ctx, "R-b-1", blueprint.Event{Name: "review_approve", Head: "p1end"}); err != nil {
		t.Fatal(err)
	}
	got := e.machine("R-b-1")
	if got.State != blueprint.Queued || got.PartIdx != 1 || got.NextSession != "part" || got.ReviewedSHA != "p1end" {
		t.Fatalf("machine %+v", got)
	}
	var title, goal string
	var parts int
	e.scan(`SELECT json_extract(spec,'$.title'), json_extract(spec,'$.goal'), json_array_length(spec,'$.parts') FROM requirements WHERE id='R-b-1'`, &title, &goal, &parts)
	if title != "part two" || goal != "g part two" || parts != 3 {
		t.Fatalf("spec top level %q/%q with %d parts", title, goal, parts)
	}
	if _, err := e.bp.Apply(ctx, "R-b-1", blueprint.Event{Name: "dispatch", DepsDone: true, LeaseOK: true, SessionID: "R-b-1-s2"}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.bp.Apply(ctx, "R-b-1", blueprint.Event{Name: "coder_ok", Turns: 3}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.bp.Apply(ctx, "R-b-1", blueprint.Event{Name: "check_pass"}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.bp.Apply(ctx, "R-b-1", blueprint.Event{Name: "review_approve", Head: "p2end"}); err != nil {
		t.Fatal(err)
	}
	e.scan(`SELECT json_extract(spec,'$.title') FROM requirements WHERE id='R-b-1'`, &title)
	if g := e.machine("R-b-1"); title != "part three" || g.PartIdx != 2 || g.State != blueprint.Queued {
		t.Fatalf("second approval: title %q machine %+v", title, g)
	}
}

// The last part's approval goes on to CI and leaves the spec alone.
func TestBundleLastApprovalLeavesTheSpecAlone(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	e := newBPEnv(t)
	e.req("R-b-2", bundleSpec(t))
	m := blueprint.New()
	m.State, m.Branch, m.PartsTotal, m.PartIdx = blueprint.Reviewing, "foreman/R-b-2", 3, 2
	e.seed("R-b-2", m)
	if _, err := e.bp.Apply(ctx, "R-b-2", blueprint.Event{Name: "review_approve", Head: "h"}); err != nil {
		t.Fatal(err)
	}
	var title string
	e.scan(`SELECT json_extract(spec,'$.title') FROM requirements WHERE id='R-b-2'`, &title)
	if g := e.machine("R-b-2"); title != "part one" || g.State != blueprint.CIWait {
		t.Fatalf("title %q machine %+v", title, g)
	}
}
