package check

import (
	"context"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/spec/model"
)

const coveredSumTest = `package sum

import "testing"

func TestSum(t *testing.T) {
	t.Parallel()
	// covers: A1
	if Sum(1, 2) != 3 {
		t.Fatal("Sum(1, 2) != 3")
	}
}
`

const coveredDiffTest = `package sum

import "testing"

// covers: A2
func TestDiff(t *testing.T) {
	t.Parallel()
	if Diff(3, 1) != 2 {
		t.Fatal("Diff(3, 1) != 2")
	}
}
`

func (w *world) redGreenReq(ids ...string) Request {
	r := w.req()
	r.RedGreen = ids
	return r
}

// test:redgreen-accepts-test-first-history (D-282): a test commit that is red,
// then the production commit, then green, with every item covered, passes.
func TestRedGreenAcceptsTestFirstHistory(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.commit(map[string]string{"sum_test.go": coveredSumTest})
	w.commit(map[string]string{"sum.go": sumGo("a + b")})
	ev, err := Run(context.Background(), w.env, w.redGreenReq("A1"))
	if err != nil || ev.Name != model.EventCheckPass {
		t.Fatalf("event %+v, %v; want check_pass", ev, err)
	}
}

// test:redgreen-rejects-green-at-commit (D-282): a test commit whose tests already
// pass proves nothing; the finding names the test and its commit.
func TestRedGreenRejectsGreenAtCommit(t *testing.T) {
	t.Parallel()
	w := newWorldSeeded(t, nil, map[string]string{"sum.go": sumGo("a + b")})
	w.commit(map[string]string{"sum_test.go": coveredSumTest})
	ev, err := Run(context.Background(), w.env, w.redGreenReq("A1"))
	if err != nil || ev.Name != model.EventCheckFail {
		t.Fatalf("event %+v, %v; want check_fail", ev, err)
	}
	if !strings.Contains(ev.Detail, "TestSum") || !strings.Contains(ev.Detail, "already passes") {
		t.Errorf("detail %q does not name TestSum as green at its commit", ev.Detail)
	}
}

// test:redgreen-rejects-mixed-commit (D-282): a commit that adds a test and
// production code together hides whether the test was ever red.
func TestRedGreenRejectsMixedCommit(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.commit(map[string]string{"sum_test.go": coveredSumTest, "sum.go": sumGo("a + b")})
	ev, err := Run(context.Background(), w.env, w.redGreenReq("A1"))
	if err != nil || ev.Name != model.EventCheckFail {
		t.Fatalf("event %+v, %v; want check_fail", ev, err)
	}
	for _, want := range []string{"TestSum", "sum.go", "test files only"} {
		if !strings.Contains(ev.Detail, want) {
			t.Errorf("detail %q lacks %q", ev.Detail, want)
		}
	}
}

// test:redgreen-requires-covers-marker (D-282, D-294): a requirement needs at least
// one covers test that went red then green; a history with none is refused.
func TestRedGreenRequiresCoversMarker(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.commit(map[string]string{"sum_test.go": sumTest})
	w.commit(map[string]string{"sum.go": sumGo("a + b")})
	ev, err := Run(context.Background(), w.env, w.redGreenReq("A1", "A2"))
	if err != nil || ev.Name != model.EventCheckFail {
		t.Fatalf("event %+v, %v; want check_fail", ev, err)
	}
	if !strings.Contains(ev.Detail, "covers") || !strings.Contains(ev.Detail, "no test") {
		t.Errorf("detail %q must say no covers test was added", ev.Detail)
	}
}

// test:redgreen-table-rows (D-282): the table of the pull request body has one row
// per acceptance item with its tests, the commit that made them red and the
// final verdict.
func TestRedGreenTableRows(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.commit(map[string]string{"sum_test.go": coveredSumTest})
	w.commit(map[string]string{"sum.go": sumGo("a + b")})
	w.commit(map[string]string{"diff_test.go": coveredDiffTest})
	w.commit(map[string]string{"diff.go": "package sum\n\nfunc Diff(a, b int) int { return a - b }\n"})
	ctx := context.Background()
	head, _ := w.git.Line(ctx, w.sess.Dir, "rev-parse", "HEAD")
	if ev, err := Run(ctx, w.env, w.redGreenReq("A1", "A2")); err != nil || ev.Name != model.EventCheckPass {
		t.Fatalf("event %+v, %v; want check_pass", ev, err)
	}
	base, err := w.integ.MergeBase(ctx, head)
	if err != nil {
		t.Fatal(err)
	}
	table, err := CoverageTable(ctx, w.integ, base, head, []CoverItem{{ID: "A1", Text: "sums"}, {ID: "A2", Text: "diffs"}})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"验收条目", "| A1 | sums | TestSum |", "| A2 | diffs | TestDiff |", "✅"} {
		if !strings.Contains(table, want) {
			t.Errorf("table lacks %q:\n%s", want, table)
		}
	}
	first, _ := w.git.Line(ctx, w.sess.Dir, "rev-list", "--reverse", "HEAD")
	if sha := strings.Fields(first)[1]; !strings.Contains(table, sha[:7]) { // [0] is the seed commit
		t.Errorf("table lacks the red commit %s of A1:\n%s", sha[:7], table)
	}
}

// test:redgreen-scan-tests (D-282): a covers marker belongs to the test it sits in or
// the one that follows its comment block.
func TestRedGreenSkipsSquashedMergeBack(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.commitMsg("Sum adds two ints\n\nStep-Head: abc\nStep-Id: r1/S1", map[string]string{"sum_test.go": coveredSumTest, "sum.go": sumGo("a + b")})
	w.commit(map[string]string{"notes.txt": "repaired\n"})
	ev, err := Run(context.Background(), w.env, w.redGreenReq("A1"))
	if err != nil || ev.Name != model.EventCheckPass {
		t.Fatalf("event %+v, %v; want check_pass", ev, err)
	}
}

func TestRedGreenScanTests(t *testing.T) {
	t.Parallel()
	src := "package x\n\n// covers: A1\nfunc TestOne(t *testing.T) {\n\t_ = 1\n\t// covers: A2, A3\n}\n\nfunc TestTwo(t *testing.T) {}\n"
	got := scanTests("x_test.go", src)
	if len(got) != 2 || got[0].Name != "TestOne" || strings.Join(got[0].Covers, ",") != "A1,A2,A3" || len(got[1].Covers) != 0 {
		t.Errorf("scan = %+v", got)
	}
	py := "def test_a():\n    # covers: A4\n    assert True\n\n# covers: A5\ndef test_b():\n    pass\n"
	g := scanTests("t/test_x.py", py)
	if len(g) != 2 || g[0].Covers[0] != "A4" || g[1].Covers[0] != "A5" {
		t.Errorf("python scan = %+v", g)
	}
}
