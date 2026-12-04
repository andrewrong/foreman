package check

import (
	"context"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/spec/model"
)

// fakeLint stands in for a lint command: it fails with a located message when a
// test file carries the word LINTME, and passes otherwise.
const fakeLint = "grep -rq --include='*_test.go' LINTME . && { echo 'sum_test.go:3:1: LINTME found (slicessort)'; exit 1; }; exit 0"

func (w *world) lintReq(ids ...string) Request {
	r := w.redGreenReq(ids...)
	r.Commands = [][]string{{"go", "test", "./..."}, {"sh", "-c", fakeLint}}
	return r
}

const lintedSumTest = coveredSumTest + "\n// LINTME\n"

// test:red-green-reports-lint-failure-as-lint (D-294): a test commit whose tests
// pass but whose lint step fails is reported as that lint failure with its
// location, not as a test that "does not fail for the right reason".
func TestRedGreenReportsLintFailureAsLint(t *testing.T) {
	t.Parallel()
	w := newWorldSeeded(t, nil, map[string]string{"sum.go": sumGo("a + b")})
	w.commit(map[string]string{"sum_test.go": lintedSumTest})
	w.commit(map[string]string{"sum_test.go": coveredSumTest}) // the lint finding is fixed later: the head is green
	ev, err := Run(context.Background(), w.env, w.lintReq("A1"))
	if err != nil || ev.Name != model.EventCheckFail {
		t.Fatalf("event %+v, %v; want check_fail", ev, err)
	}
	for _, want := range []string{"lint", "sum_test.go:3:1", "slicessort", "sh -c"} {
		if !strings.Contains(ev.Detail, want) {
			t.Errorf("detail lacks %q:\n%s", want, ev.Detail)
		}
	}
	if strings.Contains(ev.Detail, "right reason") {
		t.Errorf("a lint failure was reported as a wrong-reason test:\n%s", ev.Detail)
	}
}

// test:red-green-lists-all-violations (D-294): one finding lists the problem of every
// offending commit: a mixed commit, a covers test that was green, a lint failure.
func TestRedGreenListsAllViolations(t *testing.T) {
	t.Parallel()
	w := newWorldSeeded(t, nil, map[string]string{"diff.go": "package sum\n\nfunc Diff(a, b int) int { return a - b }\n"})
	w.commit(map[string]string{"sum_test.go": coveredSumTest, "sum.go": sumGo("a + b")})
	w.commit(map[string]string{"diff_test.go": coveredDiffTest})
	w.commit(map[string]string{"lint_test.go": "package sum\n\nimport \"testing\"\n\n// covers: A3\nfunc TestLint(t *testing.T) {}\n\n// LINTME\n"})
	w.commit(map[string]string{"lint_test.go": "package sum\n\nimport \"testing\"\n\n// covers: A3\nfunc TestLint(t *testing.T) {}\n"})
	ev, err := Run(context.Background(), w.env, w.lintReq("A1", "A2", "A3"))
	if err != nil || ev.Name != model.EventCheckFail {
		t.Fatalf("event %+v, %v; want check_fail", ev, err)
	}
	for _, want := range []string{"TestSum", "sum.go", "test files only", "TestDiff", "already passes", "TestLint", "LINTME"} {
		if !strings.Contains(ev.Detail, want) {
			t.Errorf("detail lacks %q:\n%s", want, ev.Detail)
		}
	}
}

// test:red-green-allows-uncovered-item (D-294): an acceptance item without a covers test
// does not block while another item has a red-then-green one.
func TestRedGreenAllowsUncoveredItem(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.commit(map[string]string{"sum_test.go": coveredSumTest})
	w.commit(map[string]string{"sum.go": sumGo("a + b")})
	ev, err := Run(context.Background(), w.env, w.redGreenReq("A1", "A2"))
	if err != nil || ev.Name != model.EventCheckPass {
		t.Fatalf("event %+v, %v; want check_pass", ev, err)
	}
}

// test:red-green-plain-test-may-be-green (D-294): a test without a covers marker is an
// ordinary test: it may already pass when committed.
func TestRedGreenPlainTestMayBeGreen(t *testing.T) {
	t.Parallel()
	w := newWorldSeeded(t, nil, map[string]string{"diff.go": "package sum\n\nfunc Diff(a, b int) int { return a - b }\n"})
	w.commit(map[string]string{"diff_test.go": strings.Replace(coveredDiffTest, "// covers: A2\n", "", 1)})
	w.commit(map[string]string{"sum_test.go": coveredSumTest})
	w.commit(map[string]string{"sum.go": sumGo("a + b")})
	ev, err := Run(context.Background(), w.env, w.redGreenReq("A1"))
	if err != nil || ev.Name != model.EventCheckPass {
		t.Fatalf("event %+v, %v; want check_pass", ev, err)
	}
}

// test:red-green-green-covers-test-says-how-to-fix (D-294): a covers test that was green
// before the change is told to drop the marker or to be made red first.
func TestRedGreenGreenCoversTestSaysHowToFix(t *testing.T) {
	t.Parallel()
	w := newWorldSeeded(t, nil, map[string]string{"sum.go": sumGo("a + b")})
	w.commit(map[string]string{"sum_test.go": coveredSumTest})
	ev, err := Run(context.Background(), w.env, w.redGreenReq("A1"))
	if err != nil || ev.Name != model.EventCheckFail {
		t.Fatalf("event %+v, %v; want check_fail", ev, err)
	}
	for _, want := range []string{"TestSum", "passed before the change", "remove the covers marker", "new behaviour", "fail first"} {
		if !strings.Contains(ev.Detail, want) {
			t.Errorf("detail lacks %q:\n%s", want, ev.Detail)
		}
	}
}

// test:red-green-uncovered-items (D-294): the items with no covers test added in the
// history are listed for the PR table and the reviewer.
func TestRedGreenUncoveredItems(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.commit(map[string]string{"sum_test.go": coveredSumTest})
	w.commit(map[string]string{"sum.go": sumGo("a + b")})
	ctx := context.Background()
	head, _ := w.git.Line(ctx, w.sess.Dir, "rev-parse", "HEAD")
	if ev, err := Run(ctx, w.env, w.redGreenReq("A1", "A2")); err != nil || ev.Name != model.EventCheckPass {
		t.Fatalf("event %+v, %v; want check_pass", ev, err)
	}
	base, err := w.integ.MergeBase(ctx, head)
	if err != nil {
		t.Fatal(err)
	}
	got, err := UncoveredItems(ctx, w.integ, base, head, []string{"A1", "A2"})
	if err != nil || strings.Join(got, ",") != "A2" {
		t.Fatalf("uncovered = %v, %v; want [A2]", got, err)
	}
	table, err := CoverageTable(ctx, w.integ, base, head, []CoverItem{{ID: "A1", Text: "sums"}, {ID: "A2", Text: "diffs"}})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(table, "| A2 | diffs | 无新测试：依赖既有测试/CI 或评审判断 |") {
		t.Errorf("table lacks the no-new-test row of A2:\n%s", table)
	}
}
