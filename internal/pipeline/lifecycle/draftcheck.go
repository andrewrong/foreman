package lifecycle

import (
	"context"
	"fmt"
	"strings"

	"github.com/andrewrong/foreman/internal/spec/model"
	"github.com/andrewrong/foreman/internal/spec/validate"
)

// CheckDraft is every problem the inbox would reject the draft file for, in
// the order the inbox lists them (`foreman draft check`). It is the inbox's own
// judgement and only reads: the Drafts may sit on a read-only database.
func (dr *Drafts) CheckDraft(ctx context.Context, raw []byte) []string {
	problems, _, _ := dr.judgeDraft(ctx, raw)
	return problems
}

// DraftWarnings are the advisories `foreman draft check` prints for a draft
// the inbox accepts but whose red-green proof cannot work: a requirement that
// only adds tests for behaviour that already exists cannot make a new test fail
// first (D-282, D-300: red-green is advisory, the coder may explain with a
// No-Red trailer, the reviewer decides). The heuristic prefers silence:
// either every touches entry is a test file, or the title or goal names the
// tests-only intent and every change item is about tests.
func DraftWarnings(raw []byte) []string {
	d, err := validate.DecodeDraft(raw)
	if err != nil {
		return nil
	}
	if !testsOnlyDraft(d) {
		return nil
	}
	return []string{"this requirement only adds tests for behavior that already exists, so the coder cannot show a failing test first: red-green will not be proven, the coder is expected to explain it in a No-Red trailer, and the reviewer decides whether that is acceptable. Prefer rewriting it around new behavior"}
}

func testsOnlyDraft(d model.Draft) bool {
	if s := d.SingleStep; s != nil && len(s.Touches) > 0 {
		all := true
		for _, t := range s.Touches {
			if !strings.HasSuffix(t, "_test.go") && !strings.Contains(t, "testdata/") {
				all = false
			}
		}
		if all {
			return true
		}
	}
	// Phrases that say, in the title or goal, that the requirement adds tests
	// for or covers behavior that exists already.
	head := strings.ToLower(d.Spec.Title + "\n" + d.Spec.Goal)
	if !containsAny(head, "add tests", "add test ", "add unit tests", "test coverage", "tests only",
		"already shipped", "already implemented", "already merged",
		"补测试", "补充测试", "只补", "已上线", "已实现") || len(d.Spec.Change) == 0 {
		return false
	}
	for _, c := range d.Spec.Change {
		if !containsAny(strings.ToLower(c), "test", "测试", "coverage", "覆盖") {
			return false
		}
	}
	return true
}

func containsAny(s string, subs ...string) bool {
	for _, p := range subs {
		if strings.Contains(s, p) {
			return true
		}
	}
	return false
}

// ReqIDPrefixProblem is why the served projects names do not accept the req_id,
// or "": the inbox's prefix rule without the database.
func ReqIDPrefixProblem(id string, names []string) string {
	if _, ok := ResolveIn(names)(id); ok {
		return ""
	}
	return reqIDPrefixMessage(id, names)
}

func reqIDPrefixMessage(id string, names []string) string {
	if len(names) == 1 {
		return fmt.Sprintf("req_id: %q must start with %q", id, "R-"+names[0]+"-")
	}
	return fmt.Sprintf("req_id: %q must be R-<project>-<n>, <project> one of %s", id, strings.Join(names, ", "))
}

// ResolveIn is the Resolve function of a foreman that serves names: a
// requirement id belongs to its <project> when that is served; an id without
// one belongs to the only project, if there is just one.
func ResolveIn(names []string) func(string) (string, bool) {
	return func(id string) (string, bool) {
		p := model.ProjectOf(id)
		if p == "" && len(names) == 1 {
			return names[0], true
		}
		for _, n := range names {
			if n == p && p != "" {
				return p, true
			}
		}
		return "", false
	}
}
