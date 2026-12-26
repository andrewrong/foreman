package validate

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/spec/model"
)

// bundleDraft is a ready bundle of n parts: the outer level has only the
// bundle fields (D-593 1), each part is an ordinary draft body.
func bundleDraft(n int) model.Draft {
	d := model.Draft{SchemaVersion: 1, ReqID: "R-p-1", Ready: true}
	for k := 1; k <= n; k++ {
		p := readyDraft()
		p.SchemaVersion, p.ReqID, p.Ready = 0, "", false
		p.Spec.Title = fmt.Sprintf("part %d", k)
		d.Parts = append(d.Parts, p)
	}
	return d
}

// A good bundle yields one requirement whose top-level spec is part 1 and
// whose Parts carry every part (D-593 5); the single step is part 1's.
func TestBundleDraftValid(t *testing.T) {
	problems, req, steps := Draft(bundleDraft(3))
	if len(problems) != 0 {
		t.Fatalf("good bundle: %v", problems)
	}
	if req.Spec.Title != "part 1" || len(req.Spec.Parts) != 3 || req.Spec.Parts[2].Title != "part 3" || req.Spec.Parts[0].Parts != nil {
		t.Errorf("spec: top %q parts %d", req.Spec.Title, len(req.Spec.Parts))
	}
	if req.ID != "R-p-1" || req.Branch != "foreman/R-p-1" || req.Spec.Sizing == nil || req.Spec.Parts[1].Sizing == nil || req.Spec.Parts[1].Sizing.EstLines != 100 {
		t.Errorf("requirement: %+v", req)
	}
	if len(steps) != 1 || steps[0].ReqID != "R-p-1" {
		t.Errorf("steps: %+v", steps)
	}
}

// The sanity cap, empty bundles and outer fields are refused (D-593 4); every
// message names the part.
func TestBundleDraftRejections(t *testing.T) {
	cases := map[string]struct {
		mutate func(*model.Draft)
		want   string
	}{
		"over the cap":  {func(d *model.Draft) { *d = bundleDraft(MaxBundleParts + 1) }, "20"},
		"empty":         {func(d *model.Draft) { d.Parts = []model.Draft{} }, "parts"},
		"part req_id":   {func(d *model.Draft) { d.Parts[1].ReqID = "R-p-2" }, "部分 2：req_id"},
		"part after":    {func(d *model.Draft) { d.Parts[0].After = model.AfterOf([]string{"R-p-9"}) }, "部分 1：after"},
		"part priority": {func(d *model.Draft) { d.Parts[1].Priority = "P0" }, "部分 2：priority"},
		"nested":        {func(d *model.Draft) { d.Parts[0].Parts = []model.Draft{readyDraft()} }, "部分 1：parts"},
		"outer spec":    {func(d *model.Draft) { d.Spec.Title = "x" }, "spec"},
		"outer kind":    {func(d *model.Draft) { d.Kind = "behavior" }, "kind"},
		"outer layers":  {func(d *model.Draft) { d.Layers = []string{"api"} }, "layers"},
		"outer lines":   {func(d *model.Draft) { d.EstLines = 5 }, "est_lines"},
		"part too big":  {func(d *model.Draft) { d.Parts[1].EstLines = 900 }, "部分 2：估计行数 900"},
		"part layers":   {func(d *model.Draft) { d.Parts[2].Layers = []string{"a", "b", "c"} }, "部分 3：层数 3"},
		"part accept": {func(d *model.Draft) {
			for i := 0; i < 8; i++ {
				d.Parts[0].Spec.Outcome = append(d.Parts[0].Spec.Outcome, model.Acceptance{ID: fmt.Sprintf("B%d", i), EARS: "系统应当做事", Verify: model.VerifyReading, VerifyDetail: "x"})
			}
		}, "部分 1：验收项 9 > 8"},
		"part step": {func(d *model.Draft) { d.Parts[1].SingleStep = nil }, "部分 2：single_step"},
	}
	for name, c := range cases {
		d := bundleDraft(3)
		c.mutate(&d)
		problems, _, _ := Draft(d)
		if !strings.Contains(strings.Join(problems, "\n"), c.want) {
			t.Errorf("%s: want a problem containing %q, got %v", name, c.want, problems)
		}
	}
}

// The outer level is still checked like a draft's: ready, open questions,
// schema version, after and priority.
func TestBundleOuterFieldsChecked(t *testing.T) {
	d := bundleDraft(2)
	d.Ready, d.OpenQuestions, d.Priority = false, []string{"?"}, "P9"
	got := strings.Join(firstOf(Draft(d)), "\n")
	for _, w := range []string{"ready: must be true", "open_questions", "priority"} {
		if !strings.Contains(got, w) {
			t.Errorf("want %q in %s", w, got)
		}
	}
}

func firstOf(p []string, _ model.Requirement, _ []model.Step) []string { return p }

// The submit skill's bundle example is what agents copy: it must pass the
// validator the inbox runs and really be a bundle (D-593 8).
func TestSubmitSkillBundleExampleValid(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "..", "skills", "foreman-submit", "example-bundle.json"))
	if err != nil {
		t.Fatal(err)
	}
	d, err := DecodeDraft(raw)
	if err != nil {
		t.Fatal(err)
	}
	problems, req, _ := Draft(d)
	if len(problems) != 0 {
		t.Fatalf("example-bundle.json is rejected by the inbox validator: %v", problems)
	}
	if len(d.Parts) < 2 || len(req.Spec.Parts) != len(d.Parts) {
		t.Errorf("example-bundle.json must have at least 2 parts, got %d", len(d.Parts))
	}
}

// All parts' design files live in one directory of the requirement, so two
// parts may not name different files by the same base name.
func TestBundleDesignNamesDistinct(t *testing.T) {
	d := bundleDraft(2)
	d.Parts[0].Design = []model.Design{{Path: "a/home.png", Note: "one"}}
	d.Parts[1].Design = []model.Design{{Path: "b/home.png", Note: "two"}}
	if got := strings.Join(firstOf(Draft(d)), "\n"); !strings.Contains(got, "home.png") || !strings.Contains(got, "design") {
		t.Errorf("same base name in two parts: %v", got)
	}
	d.Parts[1].Design = []model.Design{{Path: "a/home.png", Note: "same file"}}
	if problems, _, _ := Draft(d); len(problems) != 0 {
		t.Errorf("one file used by two parts: %v", problems)
	}
}

// test:bundle-draft-rejects-outer-body-fields (D-638): the body fields that no
// reader of a bundle looks at are refused at the outer level, not ignored.
func TestBundleDraftRejectsOuterBodyFields(t *testing.T) {
	cases := map[string]func(*model.Draft){
		"size":        func(d *model.Draft) { d.Size = model.SizeM },
		"single_step": func(d *model.Draft) { d.SingleStep = &model.SingleStep{Goal: "g"} },
		"design":      func(d *model.Draft) { d.Design = []model.Design{{Path: "a.html", Note: "n"}} },
		"inputs":      func(d *model.Draft) { d.Inputs = []model.Input{{Name: "n"}} },
		"assumptions": func(d *model.Draft) { d.Assumptions = []string{"x"} },
	}
	for field, mutate := range cases {
		d := bundleDraft(2)
		mutate(&d)
		problems, _, _ := Draft(d)
		want := field + ": 包草稿的外层不写 " + field + "，写在各部分里"
		if !strings.Contains(strings.Join(problems, "\n"), want) {
			t.Errorf("%s: want %q, got %v", field, want, problems)
		}
	}
}
