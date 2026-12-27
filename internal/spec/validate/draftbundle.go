package validate

import (
	"fmt"
	"reflect"

	"github.com/andrewrong/foreman/internal/spec/model"
)

// MaxBundleParts is the sanity cap on the parts of a requirement bundle
// (D-593 4); there is no business limit on a bundle's size.
const MaxBundleParts = 20

// bundleFor is DraftFor for a bundle draft (D-593): the outer level is checked
// like a draft's own bundle fields, every part like an ordinary draft body
// under the bundle's req_id, and each problem of a part carries the "部分 k："
// prefix. The Requirement's top-level spec is part 1 and its Spec.Parts hold
// every part, so every reader of the spec sees the part being built.
func bundleFor(d model.Draft, env LocalEnv) ([]string, model.Requirement, []model.Step) {
	var problems []string
	add := func(format string, args ...any) { problems = append(problems, fmt.Sprintf(format, args...)) }
	switch n := len(d.Parts); {
	case n == 0:
		add("parts: 包草稿至少要有 1 个部分")
	case n > MaxBundleParts:
		add("parts: %d 个部分，最多 %d 个（MaxBundleParts）", n, MaxBundleParts)
	}
	if !reflect.DeepEqual(d.Spec, model.Spec{}) {
		add("spec: 包草稿的外层不写 spec，写在各部分里")
	}
	if d.Kind != "" {
		add("kind: 包草稿的外层不写 kind，写在各部分里")
	}
	if len(d.Layers) > 0 {
		add("layers: 包草稿的外层不写 layers，写在各部分里")
	}
	if d.EstLines != 0 {
		add("est_lines: 包草稿的外层不写 est_lines，写在各部分里")
	}
	for _, f := range []struct {
		name string
		set  bool
	}{
		{"size", d.Size != ""},
		{"single_step", d.SingleStep != nil},
		{"design", len(d.Design) > 0},
		{"inputs", len(d.Inputs) > 0},
		{"assumptions", len(d.Assumptions) > 0},
	} {
		if f.set {
			add("%s: 包草稿的外层不写 %s，写在各部分里", f.name, f.name)
		}
	}
	var req model.Requirement
	var steps []model.Step
	var specs []model.Spec
	for i, part := range d.Parts {
		k := i + 1
		partf := func(format string, args ...any) {
			problems = append(problems, fmt.Sprintf("部分 %d：", k)+fmt.Sprintf(format, args...))
		}
		if part.ReqID != "" {
			partf("req_id: 部分内不写 req_id，它是包的 req_id")
		}
		if len(part.After) > 0 {
			partf("after: 部分内不写 after，写在包的外层")
		}
		if part.Priority != "" {
			partf("priority: 部分内不写 priority，写在包的外层")
		}
		if part.Parts != nil {
			partf("parts: 部分内不能再嵌套 parts")
		}
		// The part is judged as the ordinary draft it is, under the bundle's
		// own header; its outer fields were reported above.
		pd := part
		pd.SchemaVersion, pd.ReqID, pd.Ready, pd.OpenQuestions = DraftSchemaVersion, d.ReqID, true, nil
		pd.After, pd.Priority, pd.Parts = nil, "", nil
		ps, preq, psteps := draftFor(pd, env, splitPart)
		for _, p := range ps {
			partf("%s", p)
		}
		specs = append(specs, preq.Spec)
		if i == 0 {
			req, steps = preq, psteps
		}
	}
	byName := map[string]string{}
	for _, f := range d.AllDesign() {
		if other, ok := byName[f.Name()]; ok {
			add("design: %q and %q have the same file name %q; the files of one requirement share a directory, so rename one", other, f.Path, f.Name())
		}
		byName[f.Name()] = f.Path
	}
	// The header: schema version, ready, open questions, after, priority; the
	// part-less header draft is judged by the same code as a plain draft's.
	hp, after, prio := header(d)
	problems = append(problems, hp...)
	req.ID, req.Branch = d.ReqID, "foreman/"+d.ReqID
	req.After, req.Priority = after, prio
	req.Spec.Parts = specs
	return problems, req, steps
}
