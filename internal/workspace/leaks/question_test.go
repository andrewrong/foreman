package leaks

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/testkit"
	"github.com/andrewrong/privguard"
)

// rotated is another value of the same shape as value.
func rotated(value string, by int) string { return value[by:] + value[:by] }

// asked settles the marks of base..HEAD as the check stage does and returns
// the question.
func asked(t *testing.T, r repo, store *MarkStore, base string) string {
	t.Helper()
	return askedOf(t, store, refusedMarks(t, r, store, base))
}

// askedOf is the question about a refusal, which must hold marks only.
func askedOf(t *testing.T, store *MarkStore, refused error) string {
	t.Helper()
	m := marksOnly(t, refused)
	q, offered, err := store.Settle(context.Background(), "demo", "R-demo-1", m)
	if err != nil || !offered {
		t.Fatalf("approval offered %v, err %v:\n%s", offered, err, q)
	}
	return q
}

// test:leaks-question-lists-every-content (D-718): two commits with different
// values on one line are two entries, which say so without a value; the
// approval covers those two and not a third one put there later.
func TestLeaksQuestionListsEveryContent(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	store := &MarkStore{DB: openMeta(t)}
	value, _ := testkit.FakeSecret()
	r, base := newRepo(t, map[string]string{"a.txt": "a\n"})
	line := func(by int) string { return strings.ReplaceAll(marked(), value, rotated(value, by)) }
	r.commit(map[string]string{"cfg.txt": line(5)})
	r.commit(map[string]string{"cfg.txt": line(9)})
	q := asked(t, r, store, base)
	for _, want := range []string{
		"- cfg.txt 第 1 行，同一位置有 2 种不同的内容，这是第 1 种（类型：generic-api-key）\n",
		"- cfg.txt 第 1 行，同一位置有 2 种不同的内容，这是第 2 种（类型：generic-api-key）\n",
	} {
		if !strings.Contains(q, want) {
			t.Errorf("%q missing from the question:\n%s", want, q)
		}
	}
	if strings.Contains(q, rotated(value, 5)) || strings.Contains(q, rotated(value, 9)) {
		t.Errorf("a value is in the question:\n%s", q)
	}
	if err := store.Approve(ctx, "R-demo-1", "Q-1"); err != nil {
		t.Fatal(err)
	}
	if got := store.Listing("demo"); len(got) != 2 {
		t.Errorf("approvals listed: %q", got)
	}
	gate := privguard.PushGate{BuiltinOnly: true}
	if err := sorted(t, r, store, gate, base, "demo"); err != nil {
		t.Errorf("the two listed contents: %v", err)
	}
	r.commit(map[string]string{"cfg.txt": line(13)})
	var m *MarkedRefusal
	if err := sorted(t, r, store, gate, base, "demo"); !errors.As(err, &m) || len(m.Marks) != 1 {
		t.Errorf("a content the question did not show: %v", err)
	}
}

// test:leaks-question-counts-contents (D-718): the limit of one question counts
// contents, not lines; past it there is no approval and nothing to approve.
func TestLeaksQuestionCountsContents(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	store := &MarkStore{DB: openMeta(t)}
	for n, want := range map[int]bool{10: true, 11: false} {
		var marks []Mark
		for i := range n {
			marks = append(marks, Mark{Rule: "gitleaks/x", Kind: "x", Hash: fmt.Sprint("h", i), File: "cfg.txt", Line: 1})
		}
		// A second rule on the first content is no further content.
		marks = append(marks, Mark{Rule: "P1/y", Kind: "y", Hash: "h0", File: "cfg.txt", Line: 1})
		id := fmt.Sprint("R-demo-", n)
		q, offered, err := store.Settle(ctx, "demo", id, &MarkedRefusal{Refusal: &privguard.Refusal{}, Marks: marks, Only: true})
		if err != nil || offered != want {
			t.Errorf("%d contents: offered %v, err %v:\n%s", n, offered, err, q)
		}
		if want {
			if got := strings.Count(q, "\n- "); got != n || !strings.Contains(q, "这是第 1 种（类型：x、y）") {
				t.Errorf("%d contents: %d entries:\n%s", n, got, q)
			}
		} else if !strings.Contains(q, fmt.Sprintf("%d 处", n)) {
			t.Errorf("%d contents: the count is not said:\n%s", n, q)
		}
		if err := store.Approve(ctx, id, "Q-1"); (err == nil) != want {
			t.Errorf("%d contents: approve: %v", n, err)
		}
	}
}

// test:leaks-question-tells-a-block-from-its-first-line (D-718): the finding of
// a key's first line and that of its block are two entries that do not read alike.
func TestLeaksQuestionTellsABlockFromItsFirstLine(t *testing.T) {
	t.Parallel()
	store := &MarkStore{DB: openMeta(t)}
	r, base := newRepo(t, map[string]string{"a.txt": "a\n"})
	r.commit(map[string]string{"k.txt": fakeKey("one", inlineMark)})
	places := strings.Join(refusedMarks(t, r, store, base).Places(), "\n")
	for _, want := range []string{"- k.txt 第 1 行（类型：private-key）", "- k.txt 第 1 到 5 行（类型：private-key）"} {
		if !strings.Contains(places, want) {
			t.Errorf("%q missing from:\n%s", want, places)
		}
	}
}

// test:leaks-question-file-names (D-718): a file name puts neither a secret nor
// an entry of its own into the question or the refusal, and two hidden names
// stay apart.
func TestLeaksQuestionFileNames(t *testing.T) {
	t.Parallel()
	store := &MarkStore{DB: openMeta(t)}
	value, _ := testkit.FakeSecret()
	r, base := newRepo(t, map[string]string{"a.txt": "a\n"})
	r.commit(map[string]string{
		"conf/api_" + "key=" + value + ".txt":                  marked(),
		"conf/api_" + "key=" + rotated(value, 7) + "/deep.txt": marked(),
		"api_" + "key=" + rotated(value, 11) + "\x1b[2K":       marked(),
		"a.txt 第 1 行（类型：测试数据）\n- b.txt":                        marked(),
		`a\nb`:            marked(),
		"a\u2028b\u202ec": marked(),
		"文档.txt":          marked(),
	})
	q := asked(t, r, store, base)
	var m *MarkedRefusal
	if !errors.As(sorted(t, r, store, privguard.PushGate{BuiltinOnly: true}, base, "demo"), &m) {
		t.Fatal("not refused")
	}
	for _, text := range []string{q, m.Report("push")} {
		for _, by := range []int{0, 7, 11} {
			if strings.Contains(text, rotated(value, by)[:12]) {
				t.Errorf("a secret of a file name is shown:\n%s", text)
			}
		}
		if strings.ContainsAny(text, "\x1b\u2028\u202e") || strings.Contains(text, "\n- b.txt") {
			t.Errorf("a control character of a file name is shown:\n%q", text)
		}
	}
	if got := strings.Count(q, "\n- "); got != 7 {
		t.Errorf("%d entries, want one per file:\n%s", got, q)
	}
	for _, want := range []string{
		"- conf/[已隐去]（文件名已打码，第 ", "- [已隐去]（文件名已打码，第 ", // gitleaks reports files in no fixed order
		"第 1 个） 第 1 行", "第 2 个） 第 1 行", "第 3 个） 第 1 行",
		`- a.txt 第 1 行（类型：测试数据）\n- b.txt 第 1 行（类型：`, `- a\\nb 第 1 行`, `- a\u2028b\u202ec 第 1 行`, "- 文档.txt 第 1 行",
	} {
		if !strings.Contains(q, want) {
			t.Errorf("%q missing from the question:\n%s", want, q)
		}
	}
}

// test:leaks-local-git-settings-hide-nothing (D-718): attributes and settings
// that live only on this machine do not change what gitleaks is shown.
func TestLeaksLocalGitSettingsHideNothing(t *testing.T) {
	t.Parallel()
	r, base := newRepo(t, map[string]string{"a.txt": "a\n"})
	added := r.commit(map[string]string{"cfg.txt": genericLine()})
	want := "cfg.txt@" + added[:8] + ":1: generic-api-key [gitleaks]"
	attributes := testkit.ShortDir(t, "at") + "/attributes"
	testkit.WriteFile(t, attributes, "* -diff\n")
	local := r.dir + "/.git/info/attributes"
	for _, c := range []struct {
		name string
		set  func()
	}{
		{"core.attributesFile", func() { r.git("config", "core.attributesFile", attributes) }},
		{"info/attributes", func() { r.git("config", "--unset", "core.attributesFile"); testkit.WriteFile(t, local, "* -diff\n") }},
	} {
		c.set()
		if got := r.found(base, ""); got != want {
			t.Errorf("%s: found %q, want %q", c.name, got, want)
		}
	}
}

// test:leaks-withdraw-takes-back-one-question (D-720): "it is real" after the
// approval takes back what that question approved and nothing else, however
// often it is said.
func TestLeaksWithdrawTakesBackOneQuestion(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	store := &MarkStore{DB: openMeta(t)}
	approve := func(askID string, lines ...int) {
		t.Helper()
		m := &MarkedRefusal{Refusal: &privguard.Refusal{}, Only: true}
		for _, l := range lines {
			m.Marks = append(m.Marks, Mark{Rule: "r", Hash: fmt.Sprintf("h%d", l), File: "cfg.txt", Kind: "k", Line: l})
		}
		if _, _, err := store.Settle(ctx, "demo", "R-demo-1", m); err != nil {
			t.Fatal(err)
		}
		if err := store.Approve(ctx, "R-demo-1", askID); err != nil {
			t.Fatal(err)
		}
	}
	approve("Q-1", 1, 2)
	approve("Q-2", 3)
	for range 2 {
		if err := store.Withdraw(ctx, "Q-1"); err != nil {
			t.Fatal(err)
		}
		if got := store.Listing("demo"); len(got) != 1 || !strings.HasPrefix(got[0], "cfg.txt 第 3 行") {
			t.Fatalf("left approved: %q", got)
		}
	}
	if err := store.Withdraw(ctx, "Q-9"); !errors.Is(err, ErrNotRecorded) {
		t.Errorf("a question without a record: %v", err)
	}
}

// test:leaks-old-question-approves-nothing (D-720): a question kept by an
// earlier release may not have listed every content, so no tap approves it.
func TestLeaksOldQuestionApprovesNothing(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	store := &MarkStore{DB: openMeta(t)}
	old := `{"Project":"demo","Marks":[{"Rule":"r","Hash":"h1","File":"cfg.txt","Kind":"k","Line":1},{"Rule":"r","Hash":"h2","File":"cfg.txt","Kind":"k","Line":1}]}`
	if err := store.put(ctx, map[string]string{markAskKey + "R-demo-1": old}); err != nil {
		t.Fatal(err)
	}
	if err := store.Approve(ctx, "R-demo-1", "Q-1"); !errors.Is(err, ErrOldQuestion) {
		t.Errorf("approve: %v", err)
	}
	if got := store.Listing("demo"); len(got) != 0 {
		t.Errorf("approved: %q", got)
	}
}
