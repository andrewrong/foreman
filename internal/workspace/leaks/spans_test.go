package leaks

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/andrewrong/privguard"
)

// refusedMarks is the refusal of base..HEAD, which must hold marks only.
func refusedMarks(t *testing.T, r repo, store *MarkStore, base string) *MarkedRefusal {
	t.Helper()
	var m *MarkedRefusal
	if err := sorted(t, r, store, privguard.PushGate{BuiltinOnly: true}, base, "demo"); !errors.As(err, &m) || !m.Only {
		t.Fatalf("not refused for marks only: %v", err)
	}
	return m
}

// curlCall is a marked command whose second header is on a line of its own that
// nothing but the open bracket ties to the first.
func curlCall(second string) string {
	return "args=(curl -H \"Authorization: Bearer 0f1e2d3c4b5a69788796a5b4\" # gitleaks:allow\n  -H \"X-Other: " + second + "\"\n)\n"
}

// test:leaks-multi-line-kinds-are-never-approved (D-721): a new mark on a kind
// that can go on over several lines is offered no approval, and neither an
// approval nor a question an earlier release kept lets it through; other kinds
// keep theirs.
func TestLeaksMultiLineKindsAreNeverApproved(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	store := &MarkStore{DB: openMeta(t)}
	const rules = "[extend]\nuseDefault = true\n[[rules]]\nid = 'demo-pair'\nregex = '''demo-open[\\s\\S]{0,40}?v=([a-z0-9]{8})'''\n" +
		"[[rules]]\nid = 'demo-line'\nregex = '''demo-line=([0-9]{8})'''\n"
	r, base := newRepo(t, map[string]string{".gitleaks.toml": rules})
	whole := fakeKey("one", inlineMark)
	r.commit(map[string]string{
		"whole.txt": whole,
		"cut.txt":   whole[:strings.Index(whole, "-----END")],
		"call.sh":   curlCall("harmless"),
		"k8s.yaml":  "kind: Secret # gitleaks:allow\ndata:\n  first: MGYxZTJkM2M0YjVhNjk3ODg3OTZhNWI0\n",
		"pair.txt":  "demo-open v=0a1b2c3d # gitleaks:allow\n",
		"line.txt":  "demo-line=12345678 # gitleaks:allow\n",
	})
	m := refusedMarks(t, r, store, base)
	for _, mark := range m.Marks { // as a release before this one kept them
		if err := store.put(ctx, map[string]string{markOKKey + "demo/" + mark.Rule + "/" + mark.Hash: mark.File}); err != nil {
			t.Fatal(err)
		}
	}
	m = refusedMarks(t, r, store, base)
	var files []string
	for _, mark := range m.Marks {
		files = append(files, mark.File)
	}
	slices.Sort(files)
	if want := []string{"call.sh", "cut.txt", "k8s.yaml", "pair.txt", "whole.txt"}; !slices.Equal(slices.Compact(files), want) {
		t.Errorf("refused in %q, want %q", files, want)
	}
	if got := strings.Join(store.Listing("demo"), "\n"); strings.Contains(got, "whole.txt") || !strings.Contains(got, "line.txt") {
		t.Errorf("listed as approved: %q", got)
	}
	// One of them among contents that could be approved is enough.
	m.Marks = append([]Mark{{Rule: "r", Kind: "k", Hash: "h", File: "ok.txt", Line: 7}}, m.Marks...)
	q, offered, err := store.Settle(ctx, "demo", "R-demo-1", m)
	if err != nil || offered || !strings.Contains(q, "private-key") || !strings.Contains(q, "只能删掉") || !strings.Contains(q, "运行时生成") {
		t.Errorf("approval offered %v, err %v:\n%s", offered, err, q)
	}
	if store.Approve(ctx, "R-demo-1", "Q-1") == nil {
		t.Error("a question without an approval was approved")
	}
	old, err := json.Marshal(question{"demo", []Mark{{Rule: "P1/private-key", Kind: "private-key", Hash: "h", File: "k.txt", Line: 1}}, true})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.put(ctx, map[string]string{markAskKey + "R-demo-2": string(old)}); err != nil {
		t.Fatal(err)
	}
	if err := store.Approve(ctx, "R-demo-2", "Q-2"); !errors.Is(err, ErrOldQuestion) {
		t.Errorf("a question of an earlier release: %v", err)
	}
}

// test:leaks-old-multi-line-mark-needs-its-whole-block (D-721): a mark of the
// default branch keeps working for the block it is on while that is unchanged
// at the head, which is also read where a commit only deletes lines.
func TestLeaksOldMultiLineMarkNeedsItsWholeBlock(t *testing.T) {
	t.Parallel()
	const code = "one line of code\n\nanother paragraph\n"
	key, body := fakeKey("one", inlineMark), strings.SplitAfter(fakeKey("two", ""), "\n")[1]
	end := key[strings.Index(key, "-----END"):]
	r, base := newRepo(t, map[string]string{"k.txt": key + code, "call.sh": "true\n" + curlCall("harmless")})
	store := &MarkStore{DB: openMeta(t)}
	r.commit(map[string]string{"k.txt": "above\n" + key + "changed\n" + code, "call.sh": "false\n" + curlCall("harmless")})
	if err := sorted(t, r, store, privguard.PushGate{BuiltinOnly: true}, base, "demo"); err != nil {
		t.Errorf("an edit beside the old contents: %v", err)
	}
	clean := r.git("rev-parse", "HEAD")
	for name, steps := range map[string][]map[string]string{
		"END deleted":                     {{"k.txt": strings.Replace(key, end, "", 1) + code}},
		"a line moved in":                 {{"k.txt": strings.Replace(key, end, "note\n"+end, 1) + code}},
		"a body added, then END deleted":  {{"k.txt": key + body + code}, {"k.txt": strings.Replace(key, end, "", 1) + body + code}},
		"another header of the same curl": {{"call.sh": curlCall("other")}},
	} {
		r.git("reset", "-q", "--hard", clean)
		for _, files := range steps {
			r.commit(files)
		}
		if m := refusedMarks(t, r, store, base); len(m.Marks) == 0 || !strings.Contains("private-key curl-auth-header", m.Marks[0].Kind) {
			t.Errorf("%s: %+v", name, m.Marks)
		}
	}
}
