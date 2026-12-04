package sched

import (
	"context"
	"database/sql"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/pipeline/state"
	"github.com/andrewrong/foreman/internal/spec/model"
)

type packetWorkspace struct {
	Workspace
	specs     []DiffSpec
	uncovered []string
}

func (*packetWorkspace) Diff(context.Context, DiffSpec) string { return "plain diff" }

func (w *packetWorkspace) Packet(_ context.Context, d DiffSpec) ReviewPacket {
	w.specs = append(w.specs, d)
	return ReviewPacket{Stat: " a.go | 2 +-", Diff: "packet diff", Truncated: true, DiffBytes: 99999, Omitted: []OmittedFile{{Path: "big.go", Added: 5, Deleted: 1}}, Uncovered: w.uncovered}
}

// test:reviewer-brief-has-packet (D-155, D-047 5): a reviewer's brief carries
// the packet the workspace built, the diff starts at the step's
// last_reviewed_sha (the increment of a re-review), and the checks section
// names the acceptance verification; a coder's brief has none of it.
func TestReviewerBriefHasPacket(t *testing.T) {
	t.Parallel()
	e := newInboxEnv(t)
	ws := &packetWorkspace{}
	e.s.d.Workspace = ws
	ctx := context.Background()
	req := model.Requirement{ID: "R-p-1", Kind: "feature", Source: "owner", Priority: "P2", SpecVersion: 1, Branch: "b", Size: "s", Status: "submitted",
		Spec: model.Spec{Outcome: []model.Acceptance{{ID: "A1", EARS: "the system shall add", Verify: model.VerifyTest, VerifyDetail: "TestSum"}}}}
	if err := state.InsertRequirement(ctx, e.s.d.DB, req); err != nil {
		t.Fatal(err)
	}
	step := model.Step{ID: "R-p-1/S1", ReqID: "R-p-1", Type: "build", Goal: "g", Acceptance: []string{"A1"}, State: "running", Stage: "review"}
	if err := state.InsertStep(ctx, e.s.d.DB, e.s.d.Clock, step); err != nil {
		t.Fatal(err)
	}
	err := e.s.d.DB.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `UPDATE steps SET last_reviewed_sha = 'abc123' WHERE id = 'R-p-1/S1'`)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	st, err := e.s.loadStep(ctx, "R-p-1/S1")
	if err != nil {
		t.Fatal(err)
	}
	rq, err := e.s.loadReq(ctx, "R-p-1")
	if err != nil {
		t.Fatal(err)
	}
	b, err := e.s.contextInput(ctx, st, rq, RoleReviewer)
	if err != nil {
		t.Fatal(err)
	}
	if b.Diff != "packet diff" || b.Stat == "" || !b.Truncated || b.DiffBytes != 99999 || len(b.Omitted) != 1 || b.Omitted[0].Path != "big.go" {
		t.Errorf("brief lacks the packet: %+v", b)
	}
	if len(ws.specs) != 1 || ws.specs[0].Base != "abc123" {
		t.Errorf("diff specs = %+v; a re-review must start at last_reviewed_sha", ws.specs)
	}
	if !strings.Contains(b.Checks, "A1 verify: test TestSum") || !strings.Contains(b.Checks, "L0") {
		t.Errorf("checks = %q", b.Checks)
	}
	c, err := e.s.contextInput(ctx, st, rq, RoleCoder)
	if err != nil {
		t.Fatal(err)
	}
	if c.Checks != "" || c.Stat != "" || c.Truncated || len(c.Omitted) != 0 {
		t.Errorf("a coder brief carries review packet fields: %+v", c)
	}
}

// test:reviewer-brief-has-uncovered-items (D-294): the reviewer's brief carries the
// acceptance items the workspace reports as having no new covers test, and the
// diff spec names the step's items so the workspace can tell.
func TestReviewerBriefHasUncoveredItems(t *testing.T) {
	t.Parallel()
	e := newInboxEnv(t)
	ws := &packetWorkspace{uncovered: []string{"A2"}}
	e.s.d.Workspace = ws
	ctx := context.Background()
	req := model.Requirement{ID: "R-p-2", Kind: "feature", Source: "owner", Priority: "P2", SpecVersion: 1, Branch: "b", Size: "s", Status: "submitted",
		Spec: model.Spec{Outcome: []model.Acceptance{{ID: "A1", EARS: "sums", Verify: model.VerifyTest, VerifyDetail: "TestSum"}, {ID: "A2", EARS: "diffs", Verify: model.VerifyTest, VerifyDetail: "TestDiff"}}}}
	if err := state.InsertRequirement(ctx, e.s.d.DB, req); err != nil {
		t.Fatal(err)
	}
	step := model.Step{ID: "R-p-2/S1", ReqID: "R-p-2", Type: "build", Goal: "g", Acceptance: []string{"A1", "A2"}, State: "running", Stage: "review"}
	if err := state.InsertStep(ctx, e.s.d.DB, e.s.d.Clock, step); err != nil {
		t.Fatal(err)
	}
	st, _ := e.s.loadStep(ctx, "R-p-2/S1")
	rq, _ := e.s.loadReq(ctx, "R-p-2")
	b, err := e.s.contextInput(ctx, st, rq, RoleReviewer)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(b.Uncovered, ",") != "A2" {
		t.Errorf("brief.Uncovered = %v; want [A2]", b.Uncovered)
	}
	if len(ws.specs) != 1 || strings.Join(ws.specs[0].Items, ",") != "A1,A2" {
		t.Errorf("diff specs = %+v; want the step's items A1,A2", ws.specs)
	}
}
