package e2e

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	. "github.com/andrewrong/foreman/internal/app/e2e/kit"
	"github.com/andrewrong/foreman/internal/harness/api"
	"github.com/andrewrong/foreman/internal/pipeline/state"
	"github.com/andrewrong/foreman/internal/spec/model"
	"github.com/andrewrong/foreman/internal/spec/validate"
)

// test:blueprint-inputs-reach-sessions (D-522): the real samples and
// assumptions of a draft reach the coder and the reviewer. The coder's
// context.md lists the file path, the file holds the sample verbatim and
// the reviewer is told to check the tests use it.
func TestBlueprintInputsReachSessions(t *testing.T) {
	t.Parallel()
	raw, err := os.ReadFile(filepath.Join("..", "..", "..", "skills", "foreman-submit", "example-with-inputs.json"))
	if err != nil {
		t.Fatal(err)
	}
	d, err := validate.DecodeDraft(raw)
	if err != nil {
		t.Fatal(err)
	}
	if probs, _, _ := validate.Draft(d); len(probs) > 0 {
		t.Fatal(probs)
	}
	q := NewScriptQueue(t)
	q.Push(api.RoleCoder, CoderCommits("implement Sum", map[string]string{"sum.go": SumGo, "sum_test.go": SumTst}))
	f, a, clk, _ := WorldWith(t, q, 0)
	req := model.Requirement{ID: ReqID, Kind: model.KindFeature, Source: model.SourceOwner, Priority: model.P2, Flow: model.FlowBlueprint,
		SpecVersion: 1, Branch: "foreman/" + ReqID, Hold: model.HoldNone, Status: model.StatusSubmitted, Size: model.SizeS,
		Spec: model.Spec{Title: "add Sum", Goal: "Sum adds two ints", Change: []string{"sum.go"},
			Outcome: []model.Acceptance{{ID: "A1", EARS: "When Sum(1,2) is called the system shall return 3",
				Verify: model.VerifyTest, VerifyDetail: "go test ./...", SandboxOK: true}},
			Inputs: append(d.Inputs, model.Input{Name: "old", Kind: "cli", Sample: `{"account":"AB-77310024"}`}), Assumptions: d.Assumptions}} // "old": accepted before D-666
	if err := state.InsertRequirement(context.Background(), a.Stores.Work, req); err != nil {
		t.Fatal(err)
	}
	// Run directories are removed once results are committed (D-086): copy the
	// contexts and sample files out after every tick.
	contexts, files := map[string]string{}, map[string]string{}
	collect := CollectContexts(f, contexts)
	var st string
	for tick := 1; tick <= 200 && st != "done"; tick++ {
		clk.Advance(5 * time.Second)
		if _, err := a.Sched.Tick(context.Background()); err != nil {
			t.Fatalf("tick %d: %v", tick, err)
		}
		a.Sched.WaitSessions()
		collect()
		ms, _ := filepath.Glob(filepath.Join(f.Home, "runs", "*", "inputs", "*"))
		for _, m := range ms {
			if b, err := os.ReadFile(m); err == nil {
				files[m] = string(b)
			}
		}
		Query(t, a, `SELECT COALESCE(json_extract(bp, '$.state'), 'drafted') FROM requirements WHERE id = 'R-m1'`, &st)
	}
	if st != "done" {
		t.Fatalf("blueprint state %q, want done", st)
	}
	var coder, reviewer string
	Query(t, a, `SELECT id FROM runs WHERE req_id = 'R-m1' AND role = 'coder' ORDER BY length(id), id LIMIT 1`, &coder)
	Query(t, a, `SELECT id FROM runs WHERE req_id = 'R-m1' AND role = 'reviewer' ORDER BY length(id), id LIMIT 1`, &reviewer)
	path := filepath.Join(f.Home, "runs", coder, "inputs", "01-usage-json.fake.json")
	old := filepath.Join(f.Home, "runs", coder, "inputs", "03-old")
	if got := files[path]; got != d.Inputs[0].Sample {
		t.Errorf("sample file %s = %q, want the draft's sample", path, got)
	}
	sec := Sections(contexts[coder])
	for _, want := range []string{path + "` (faked", "must use them", "no sample", old + "` (not proven fake"} {
		if !strings.Contains(sec["Real input samples"], want) {
			t.Errorf("coder samples section lacks %q:\n%s", want, sec["Real input samples"])
		}
	}
	if !strings.Contains(sec["Unverified assumptions"], d.Assumptions[0]) {
		t.Errorf("coder context lacks the assumptions:\n%s", contexts[coder])
	}
	rsec := Sections(contexts[reviewer])
	if !strings.Contains(rsec["Real input samples"], "Check that the tests") || !strings.Contains(rsec["Unverified assumptions"], d.Assumptions[0]) {
		t.Errorf("reviewer context lacks the samples or assumptions:\n%s", contexts[reviewer])
	}
}
