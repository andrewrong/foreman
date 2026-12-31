package leaks

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/andrewrong/privguard"
)

// brokenKeys are marked key blocks whose end is not where it should be, by form.
func brokenKeys(seed string) map[string]string {
	whole := fakeKey(seed, inlineMark)
	lines := strings.SplitAfter(whole, "\n")
	body, end := strings.Join(lines[1:4], ""), lines[4]
	return map[string]string{
		"no end":        lines[0] + body,
		"end cut off":   lines[0] + body + strings.TrimRight(end, "-\n") + "\n",
		"early key":     lines[0] + strings.Repeat("harmless ", 9) + "\nKEY-----\n" + body + end,
		"another end":   lines[0] + body + strings.Replace(end, "PRIVATE", "RSA PRIVATE", 1),
		"body past end": lines[0] + strings.Repeat("harmless ", 9) + "\n" + end + body + end,
	}
}

// refusedMarks is the refusal of base..HEAD, which must hold marks only.
func refusedMarks(t *testing.T, r repo, store *MarkStore, base string) *MarkedRefusal {
	t.Helper()
	var m *MarkedRefusal
	if err := sorted(t, r, store, privguard.PushGate{BuiltinOnly: true}, base, "demo"); !errors.As(err, &m) || !m.Only {
		t.Fatalf("not refused for marks only: %v", err)
	}
	return m
}

// approve lets the marks of base..HEAD through, as the owner's tap does.
func approve(t *testing.T, r repo, store *MarkStore, base string) {
	t.Helper()
	asked(t, r, store, base)
	if err := store.Approve(context.Background(), "R-demo-1", "Q-1"); err != nil {
		t.Fatal(err)
	}
	if err := sorted(t, r, store, privguard.PushGate{BuiltinOnly: true}, base, "demo"); err != nil {
		t.Fatalf("the approved content: %v", err)
	}
}

// test:leaks-key-without-an-end-is-never-approved (D-721): when the end of a
// private key cannot be told, the question says why and offers no approval, two
// bodies are two entries, and an approval an earlier release kept for the first
// line lets neither body through.
func TestLeaksKeyWithoutAnEndIsNeverApproved(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	store := &MarkStore{DB: openMeta(t)}
	header, _, _ := strings.Cut(fakeKey("one", inlineMark), "\n")
	old := fmt.Sprintf("%sdemo/P1/private-key/%x", markOKKey, sha256.Sum256([]byte(header)))
	if err := store.put(ctx, map[string]string{old: "k.txt 第 1 行"}); err != nil {
		t.Fatal(err)
	}
	r, base := newRepo(t, map[string]string{"a.txt": "a\n"})
	r.commit(brokenKeys("one"))
	r.commit(brokenKeys("two")) // the first lines stay, only the bodies change
	m := refusedMarks(t, r, store, base)
	places := strings.Join(m.Places(), "\n")
	for form := range brokenKeys("") {
		for i := 1; i <= 2; i++ {
			if want := fmt.Sprintf("- %s 第 1 行，同一位置有 2 种不同的内容，这是第 %d 种（类型：private-key）", form, i); !strings.Contains(places, want) {
				t.Errorf("%q missing from:\n%s", want, places)
			}
		}
	}
	// One such key among contents that could be approved is enough.
	m.Marks = append([]Mark{{Rule: "r", Kind: "k", Hash: "h", File: "ok.txt", Line: 7}}, m.Marks[0])
	q, offered, err := store.Settle(ctx, "demo", "R-demo-1", m)
	if err != nil || offered || !strings.Contains(q, m.Marks[1].File+" 第 1 行找不到私钥的结尾") || !strings.Contains(q, "不能放行") {
		t.Errorf("approval offered %v, err %v:\n%s", offered, err, q)
	}
	if store.Approve(ctx, "R-demo-1", "Q-1") == nil {
		t.Error("a question without an approval was approved")
	}
}

// test:leaks-key-approval-is-tied-to-the-body (D-721): a key too short for
// gitleaks is found by its first line alone; its approval still covers the whole
// block, so another body is asked about, in the same file or another one.
func TestLeaksKeyApprovalIsTiedToTheBody(t *testing.T) {
	t.Parallel()
	short := func(body string) string {
		lines := strings.SplitAfter(fakeKey("x", inlineMark), "\n")
		return lines[0] + body + "\n" + lines[4]
	}
	store := &MarkStore{DB: openMeta(t)}
	r, base := newRepo(t, map[string]string{"a.txt": "a\n"})
	r.commit(map[string]string{"k.txt": short("harmless")})
	approve(t, r, store, base)
	r.commit(map[string]string{"k.txt": short("other"), "l.txt": short("third")})
	if m := refusedMarks(t, r, store, base); len(m.Marks) != 2 || m.Marks[0].Hash == m.Marks[1].Hash {
		t.Errorf("another body in the same file and in another one: %+v", m.Marks)
	}
}

// test:leaks-old-key-mark-covers-only-its-body (D-721): a marked first line the
// default branch has keeps working for the body below it, and only for that one.
func TestLeaksOldKeyMarkCoversOnlyItsBody(t *testing.T) {
	t.Parallel()
	const code = "one line of code\n\nanother paragraph\n"
	old, other := brokenKeys("one")["no end"], brokenKeys("two")["no end"]
	r, base := newRepo(t, map[string]string{"k.txt": old + code})
	store := &MarkStore{DB: openMeta(t)}
	r.commit(map[string]string{"k.txt": old + "changed\n" + code + "more\n"})
	if err := sorted(t, r, store, privguard.PushGate{BuiltinOnly: true}, base, "demo"); err != nil {
		t.Errorf("an edit beside an old key: %v", err)
	}
	clean := r.git("rev-parse", "HEAD")
	for name, next := range map[string]string{"in its place": other + code, "beside it": old + code + other} {
		r.git("reset", "-q", "--hard", clean)
		r.commit(map[string]string{"k.txt": next})
		if m := refusedMarks(t, r, store, clean); len(m.Marks) != 1 {
			t.Errorf("another body %s: %+v", name, m.Marks)
		}
	}
}

// test:leaks-open-matches-are-approved-to-their-end (D-721): gitleaks stops at
// the first value of a Kubernetes secret and of a curl command; the approval
// covers the rest too.
func TestLeaksOpenMatchesAreApprovedToTheirEnd(t *testing.T) {
	t.Parallel()
	value := func(seed string) string { return fmt.Sprintf("%x", sha256.Sum256([]byte(seed)))[:32] }
	files := func(second, after string) map[string]string {
		return map[string]string{
			"k8s.yaml": "kind: Secret # gitleaks:allow\ndata:\n  first: " + value("a") + "\n  second: " + value(second) + "\n---\nkind: Pod\n" + after,
			"call.sh": "curl -H \"Authorization: Bearer " + value("a") + "\" $(: gitleaks:allow) \\\n  -H \"X-Other: " + value(second) +
				"\" \\\n  https://x.example\necho done\n" + after,
		}
	}
	store := &MarkStore{DB: openMeta(t)}
	r, base := newRepo(t, map[string]string{"a.txt": "a\n"})
	r.commit(files("b", ""))
	r.commit(files("b", "an edit past the content\n"))
	approve(t, r, store, base)
	if got := store.Listing("demo"); len(got) != 2 {
		t.Errorf("approved: %q", got)
	}
	r.commit(files("c", ""))
	if m := refusedMarks(t, r, store, base); len(m.Marks) != 2 {
		t.Errorf("another second value in both: %+v", m.Marks)
	}
}
