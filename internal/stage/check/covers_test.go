package check

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/andrewrong/foreman/internal/spec/model"
	wsgit "github.com/andrewrong/foreman/internal/workspace/git"
	"github.com/andrewrong/foreman/internal/workspace/integrate"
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

// test:redgreen-table-rows (D-282): the table of the pull request body has one row
// per acceptance item with its tests, the commit that added them and the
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
	checkWant(t, w.env, w.req(), model.EventCheckPass)
	base, err := w.integ.MergeBase(ctx, head)
	if err != nil {
		t.Fatal(err)
	}
	table, err := CoverageTable(ctx, w.integ, base, head, []CoverItem{{ID: "A1", Text: "sums"}, {ID: "A2", Text: "diffs"}})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"验收条目", "| 添加提交 |", "| A1 | sums | TestSum |", "| A2 | diffs | TestDiff |", "✅"} {
		if !strings.Contains(table, want) {
			t.Errorf("table lacks %q:\n%s", want, table)
		}
	}
	first, _ := w.git.Line(ctx, w.sess.Dir, "rev-list", "--reverse", "HEAD")
	if sha := strings.Fields(first)[1]; !strings.Contains(table, sha[:7]) { // [0] is the seed commit
		t.Errorf("table lacks the adding commit %s of A1:\n%s", sha[:7], table)
	}
}

// One git log reads the range and one cat-file batch each commit's test files
// and the head's (D-697).
func TestCoversReadsInBatches(t *testing.T) {
	t.Parallel()
	var starts atomic.Int64
	w := newWorldExec(t, func(ctx context.Context, c wsgit.Command) (wsgit.Result, error) {
		starts.Add(1)
		return wsgit.OSExec(ctx, c)
	})
	w.commit(map[string]string{"sum_test.go": coveredSumTest, "diff_test.go": coveredDiffTest})
	w.commit(map[string]string{"sum.go": sumGo("a + b")})
	w.commit(map[string]string{"sum_test.go": coveredSumTest + "\n// touched\n", "diff_test.go": coveredDiffTest + "\n// touched\n"})
	head, base := w.coversRange(t)
	starts.Store(0)
	table, err := CoverageTable(context.Background(), w.integ, base, head, []CoverItem{{ID: "A1"}, {ID: "A2"}})
	if err != nil || !strings.Contains(table, "TestSum") || !strings.Contains(table, "TestDiff") {
		t.Fatalf("table: %v\n%s", err, table)
	}
	if n := starts.Load(); n != 4 {
		t.Errorf("%d git processes, want 4: the log, two commits with test files, the head", n)
	}
}

func (w *world) coversRange(t *testing.T) (head, base string) {
	t.Helper()
	ctx := context.Background()
	head, err := w.integ.FetchFromSession(ctx, w.sess.Dir, w.sess.Branch, integrate.StepRefPrefix+"steps/r1/S1")
	if err != nil {
		t.Fatal(err)
	}
	if base, err = w.integ.MergeBase(ctx, head); err != nil {
		t.Fatal(err)
	}
	return head, base
}

// While CI runs the table is asked for every tick: the same base and head are
// read once (D-697).
func TestCoversHistoryIsReadOncePerRange(t *testing.T) {
	t.Parallel()
	var starts atomic.Int64
	var fail atomic.Bool
	w := newWorldExec(t, func(ctx context.Context, c wsgit.Command) (wsgit.Result, error) {
		starts.Add(1)
		if fail.Load() {
			return wsgit.Result{ExitCode: 128}, nil
		}
		return wsgit.OSExec(ctx, c)
	})
	ctx := context.Background()
	items := []CoverItem{{ID: "A1", Text: "sums"}, {ID: "A2", Text: "diffs"}}
	table := func(base, head string, items []CoverItem) (string, int64) {
		t.Helper()
		starts.Store(0)
		out, err := CoverageTable(ctx, w.integ, base, head, items)
		if err != nil {
			t.Fatal(err)
		}
		return out, starts.Load()
	}
	w.commit(map[string]string{"sum_test.go": coveredSumTest})
	head, base := w.coversRange(t)

	fail.Store(true)
	if out, err := CoverageTable(ctx, w.integ, base, head, items); err == nil {
		t.Fatalf("a failing git gave a table:\n%s", out)
	}
	fail.Store(false)
	first, n := table(base, head, items) // the failure was not kept
	if n == 0 || !strings.Contains(first, "| A1 | sums | TestSum |") {
		t.Fatalf("first table after %d processes:\n%s", n, first)
	}
	if again, n := table(base, head, items); n != 0 || again != first {
		t.Errorf("same range: %d processes, table:\n%s", n, again)
	}
	if other, n := table(base, head, []CoverItem{{ID: "A1", Text: "reworded"}}); n != 0 || !strings.Contains(other, "| A1 | reworded | TestSum |") {
		t.Errorf("other items over the same range: %d processes, table:\n%s", n, other)
	}
	// a name that can move is read every time
	for range 2 {
		if _, n := table(base, "HEAD", items); n == 0 {
			t.Error("a ref name was answered from the cache")
		}
	}

	w.commit(map[string]string{"diff_test.go": coveredDiffTest})
	next, _ := w.coversRange(t)
	if moved, n := table(base, next, items); n == 0 || !strings.Contains(moved, "| A2 | diffs | TestDiff |") {
		t.Errorf("new head: %d processes, table:\n%s", n, moved)
	}
	if _, n := table(next, next, items); n == 0 {
		t.Error("new base: answered from the cache")
	}
}

// test:red-green-head-covers-decide (D-295): the covers markers at the head
// decide which items have a new test, and a test is the same test when package and
// name match, whatever file it sits in.
func TestRedGreenHeadCoversDecide(t *testing.T) {
	t.Parallel()
	w := newWorldSeeded(t, nil, map[string]string{"sum_test.go": coveredSumTest})
	w.commit(map[string]string{"sum_test.go": "package sum\n", "sum2_test.go": coveredSumTest}) // moved: not new
	w.commit(map[string]string{"diff_test.go": coveredDiffTest})
	w.commit(map[string]string{"diff_test.go": strings.Replace(coveredDiffTest, "// covers: A2\n", "", 1)}) // marker dropped
	ctx := context.Background()
	head, err := w.integ.FetchFromSession(ctx, w.sess.Dir, w.sess.Branch, integrate.StepRefPrefix+"steps/r1/S1")
	if err != nil {
		t.Fatal(err)
	}
	base, err := w.integ.MergeBase(ctx, head)
	if err != nil {
		t.Fatal(err)
	}
	got, err := UncoveredItems(ctx, w.integ, base, head, []string{"A1", "A2"})
	if err != nil || strings.Join(got, ",") != "A1,A2" {
		t.Fatalf("uncovered = %v, %v; want [A1 A2]", got, err)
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
	head, err := w.integ.FetchFromSession(ctx, w.sess.Dir, w.sess.Branch, integrate.StepRefPrefix+"steps/r1/S1")
	if err != nil {
		t.Fatal(err)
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
