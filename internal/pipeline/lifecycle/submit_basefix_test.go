package lifecycle

import (
	"context"
	"testing"

	"github.com/andrewrong/foreman/internal/spec/model"
)

func baseFixDraft(title string) model.Draft {
	return model.Draft{SchemaVersion: 1, Size: model.SizeS, Ready: true, Kind: "behavior", Layers: []string{"compute"}, EstLines: 100,
		Priority: "P0",
		Spec: model.Spec{Title: title, Goal: "Fix the red base.", Change: []string{"calc"},
			Bug:     &model.BugInfo{Observed: "ci-go failed: go test (ubuntu)", Expected: "base green", Repro: []string{"go test ./..."}, CauseStatus: model.CauseSuspected},
			Outcome: []model.Acceptance{{ID: "A1", EARS: "系统应当使基线通过", Verify: model.VerifyTest, VerifyDetail: "go test ./calc/...", SandboxOK: true}}},
		SingleStep: &model.SingleStep{Goal: "fix base", Acceptance: []string{"A1"}, Touches: []string{"calc"}}}
}

// SubmitBaseFix stores a nightly P0 bug requirement that remembers the red sha
// (RES-BASE, D-067), and asks twice for the same sha return the same requirement.
func TestSubmitBaseFixOncePerSha(t *testing.T) {
	t.Parallel()
	e := newInboxEnv(t)
	ctx := context.Background()
	id, problems, err := e.s.SubmitBaseFix(ctx, "p", "sha1", baseFixDraft("fix base sha1"))
	if err != nil || len(problems) > 0 {
		t.Fatalf("submit: %v %v", problems, err)
	}
	var kind, source, prio, fixSHA string
	e.row(`SELECT kind, source, priority, COALESCE(base_fix_sha, '') FROM requirements WHERE id = '`+id+`'`, &kind, &source, &prio, &fixSHA)
	if kind != "bug" || source != "nightly" || prio != "P0" || fixSHA != "sha1" {
		t.Fatalf("stored kind=%s source=%s priority=%s base_fix_sha=%s", kind, source, prio, fixSHA)
	}
	again, _, err := e.s.SubmitBaseFix(ctx, "p", "sha1", baseFixDraft("fix base sha1 again"))
	if err != nil || again != id {
		t.Fatalf("second submit for the same sha = %q, %v; want %q", again, err, id)
	}
	other, _, err := e.s.SubmitBaseFix(ctx, "p", "sha2", baseFixDraft("fix base sha2"))
	if err != nil || other == id {
		t.Fatalf("new sha = %q, %v; want a new requirement", other, err)
	}
	var n int
	e.row(`SELECT COUNT(*) FROM requirements`, &n)
	if n != 2 {
		t.Fatalf("%d requirements stored, want 2", n)
	}
}
