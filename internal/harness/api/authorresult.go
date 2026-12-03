package api

import "strings"

// TestPlanItem maps one checklist item to the tests that prove it (D-245).
type TestPlanItem struct {
	Item  string        `json:"item"`
	Tests []PlannedTest `json:"tests"`
}

// PlannedTest is one test the author wrote: its name, the file holding it and
// what it asserts.
type PlannedTest struct {
	Name    string `json:"name"`
	File    string `json:"file"`
	Asserts string `json:"asserts"`
}

// validateAuthor checks the author's ok result: the tests are committed and the
// plan covers every checklist item, each with at least one uniquely named test.
func validateAuthor(r *Result, ctx ResultContext, bad func(string, ...any)) {
	if len(r.Commits) < 1 {
		bad("commits: at least 1 required for author ok (commit the tests)")
	}
	for _, c := range r.Commits {
		if !fullSHA(c) {
			bad("commits: %q is not a full 40-character lowercase hex commit id (no abbreviations)", c)
		}
	}
	if len(r.TestPlan) == 0 {
		bad("test_plan required for author ok: one entry per checklist item")
		return
	}
	known := map[string]bool{}
	for _, id := range ctx.AcceptanceIDs {
		known[id] = true
	}
	planned := map[string]bool{}
	names := map[string]string{}
	for _, it := range r.TestPlan {
		if len(known) > 0 && !known[it.Item] {
			bad("test_plan: item %s is not on the checklist", it.Item)
		}
		planned[it.Item] = true
		if len(it.Tests) == 0 {
			bad("test_plan: %s has no test", it.Item)
		}
		for _, t := range it.Tests {
			if strings.TrimSpace(t.Name) == "" || strings.TrimSpace(t.File) == "" || strings.TrimSpace(t.Asserts) == "" {
				bad("test_plan: %s has a test without name, file or asserts (all three required)", it.Item)
				continue
			}
			if prev, dup := names[t.Name]; dup {
				bad("test_plan: test name %s is used by both %s and %s", t.Name, prev, it.Item)
			}
			names[t.Name] = it.Item
		}
	}
	for _, id := range ctx.AcceptanceIDs {
		if !planned[id] {
			bad("test_plan: checklist item %s has no entry", id)
		}
	}
}
