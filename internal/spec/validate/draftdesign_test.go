package validate

import (
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/spec/model"
)

// test:draft-design-rules (D-524): a draft may attach design files; only
// relative, clean paths of an allowed type with a plain unique file name pass,
// and the requirement keeps them. A draft without the field is judged as before.
func TestDraftDesignRules(t *testing.T) {
	d := exampleDraft(t, "example-draft.json")
	if p := draftErrs(d); p != "" {
		t.Fatalf("no design: %s", p)
	}
	ok := []model.Design{{Path: "design/home.html", Note: "source"}, {Path: "design/home.png"}, {Path: "a.jpg"}, {Path: "s.svg"}, {Path: "x/site.css"}, {Path: "UP.PNG"}}
	d.Design = ok
	probs, req, _ := Draft(d)
	if len(probs) > 0 {
		t.Fatalf("valid design rejected: %v", probs)
	}
	if len(req.Spec.Design) != len(ok) || req.Spec.Design[0].Path != "design/home.html" {
		t.Errorf("requirement spec lost the design: %+v", req.Spec.Design)
	}
	bad := map[string][]model.Design{
		"E-SPEC.design.path": {{Path: "../x.png"}, {Path: "/etc/x.png"}, {Path: "a/../../x.png"}, {Path: "a//b.png"}, {Path: `a\b.png`}, {Path: ""}},
		"E-SPEC.design.type": {{Path: "run.sh"}, {Path: "noext"}, {Path: "a.png.exe"}},
		"E-SPEC.design.name": {{Path: "bad name.png"}, {Path: ".hidden.png"}},
	}
	for code, list := range bad {
		for _, x := range list {
			d.Design = []model.Design{x}
			if got := draftErrs(d); !strings.Contains(got, code) {
				t.Errorf("%+v: want %s, got %q", d.Design, code, got)
			}
		}
	}
	d.Design = []model.Design{{Path: "a/home.png"}, {Path: "b/home.png"}}
	if got := draftErrs(d); !strings.Contains(got, "E-SPEC.design.name") {
		t.Errorf("two files with one name: %q", got)
	}
	d.Design = nil
	for i := 0; i <= MaxDesignFiles; i++ {
		d.Design = append(d.Design, model.Design{Path: "f" + strings.Repeat("a", i) + ".png"})
	}
	if got := draftErrs(d); !strings.Contains(got, "E-SPEC.design.count") {
		t.Errorf("too many files: %q", got)
	}
}

// test:draft-design-example (D-524): the skill's design example is a valid draft.
func TestDraftDesignExample(t *testing.T) {
	d := exampleDraft(t, "example-with-design.json")
	if len(d.Design) < 2 {
		t.Fatalf("the example must attach the source and a screenshot: %+v", d.Design)
	}
	if p := draftErrs(d); p != "" {
		t.Errorf("example-with-design.json: %s", p)
	}
}
