package leaks

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/andrewrong/privguard"

	"github.com/andrewrong/foreman/internal/testkit"
)

// refusedMarks is the refusal of base..HEAD, which must hold marks only.
func refusedMarks(t *testing.T, r repo, store *MarkStore, base string) *MarkedRefusal {
	t.Helper()
	return marksOnly(t, sorted(t, r, store, privguard.PushGate{BuiltinOnly: true}, base, "demo"))
}

func marksOnly(t *testing.T, err error) *MarkedRefusal {
	t.Helper()
	var m *MarkedRefusal
	if !errors.As(err, &m) || !m.Only {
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

// fakeValue is a value with the look of a credential.
func fakeValue(seed string) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(seed)))[:40]
}

// secretYaml and curlLines are marked blocks of two values, which only gitleaks
// finds, and by their first value alone.
func secretYaml(mark, second string) string {
	return "kind: Secret" + mark + "\ndata:\n  first: " + fakeValue("a") + "\n  second: " + fakeValue(second) + "\n"
}

func curlLines(mark, second string) string {
	return "a=(curl \\\n -H \"Authorization: Bearer " + fakeValue("b") + "\" #" + mark + "\n -H \"Authorization: Bearer " + fakeValue(second) + "\")\n"
}

// endMarked is fakeKey with the mark on the END line.
func endMarked(seed, mark string) string {
	return strings.TrimSuffix(fakeKey(seed, ""), "\n") + mark + "\n"
}

// test:leaks-old-multi-line-mark-needs-its-whole-block (D-721): a mark of the
// default branch keeps working for the block it is on while that is unchanged
// at the head, wherever it is then; a changed block is refused, whichever
// scanner finds it and whether or not the mark stays.
func TestLeaksOldMultiLineMarkNeedsItsWholeBlock(t *testing.T) {
	t.Parallel()
	const code = "one line of code\n\nanother paragraph\n"
	key, body := fakeKey("one", inlineMark), strings.SplitAfter(fakeKey("two", ""), "\n")[1]
	end := key[strings.Index(key, "-----END"):]
	atEnd := endMarked("one", inlineMark)
	seed := map[string]string{"k.txt": key + code, "e.txt": code + atEnd + code, "call.sh": "true\n" + curlCall("harmless"),
		"c.sh": curlLines(inlineMark, "old"), "s.yaml": secretYaml(inlineMark, "old")}
	// Each case has a repository of its own and runs beside the others: one
	// after another they took 64-70s on a loaded CI runner (D-268, D-737).
	check := func(name string, steps []map[string]string, judge func(*testing.T, error)) {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r, base := newRepo(t, seed)
			for _, files := range steps {
				r.commit(files)
			}
			judge(t, sorted(t, r, &MarkStore{DB: openMeta(t)}, privguard.PushGate{BuiltinOnly: true}, base, "demo"))
		})
	}
	for name, files := range map[string]map[string]string{
		"edits beside": {"k.txt": "above\n" + key + "changed\n" + code, "e.txt": atEnd + code, "call.sh": "false\n" + curlCall("harmless"),
			"c.sh": "true\n" + curlLines(inlineMark, "old"), "s.yaml": "# note\n" + secretYaml(inlineMark, "old")},
		"renamed, with other line ends": {"k.txt": "", "moved/k.txt": strings.ReplaceAll(key+code, "\n", "\r\n"),
			"c.sh": "", "d.sh": curlLines(inlineMark, "old"), "s.yaml": "", "t.yaml": strings.ReplaceAll(secretYaml(inlineMark, "old"), "\n", "\r\n")},
	} {
		check(name, []map[string]string{files}, func(t *testing.T, err error) {
			if err != nil {
				t.Error(err)
			}
		})
	}
	const all = "curl-auth-header kubernetes-secret-yaml private-key"
	for name, c := range map[string]struct {
		kinds string
		steps []map[string]string
	}{
		"END deleted":                   {"private-key", []map[string]string{{"k.txt": strings.Replace(key, end, "", 1) + code}}},
		"a line moved in":               {"private-key", []map[string]string{{"k.txt": strings.Replace(key, end, "note\n"+end, 1) + code}}},
		"a body added, then no END":     {"private-key", []map[string]string{{"k.txt": key + body + code}, {"k.txt": strings.Replace(key, end, "", 1) + body + code}}},
		"the same with the mark at END": {"private-key", []map[string]string{{"e.txt": atEnd + body}, {"e.txt": strings.Split(atEnd, "-----END")[0] + body}}},
		"another header":                {"curl-auth-header", []map[string]string{{"call.sh": "true\n" + curlCall("other")}}},
		"a value added below":           {"kubernetes-secret-yaml", []map[string]string{{"s.yaml": secretYaml(inlineMark, "old") + "  third: " + fakeValue("new") + "\n"}}},
		"swapped":                       {all, []map[string]string{{"e.txt": code + endMarked("two", inlineMark) + code, "c.sh": curlLines(inlineMark, "new"), "s.yaml": secretYaml(inlineMark, "new")}}},
		"swapped, mark deleted":         {all, []map[string]string{{"e.txt": code + endMarked("two", "") + code, "c.sh": curlLines("", "new"), "s.yaml": secretYaml("", "new")}}},
		"swapped and renamed":           {all, []map[string]string{{"f.txt": code + endMarked("two", inlineMark) + code, "d.sh": curlLines(inlineMark, "new"), "t.yaml": secretYaml(inlineMark, "new")}}},
	} {
		check(name, c.steps, func(t *testing.T, err error) {
			var refused *privguard.Refusal
			if !errors.As(err, &refused) {
				t.Fatalf("not refused: %v", err)
			}
			var kinds []string
			for _, f := range refused.Findings {
				kinds = append(kinds, f.Kind)
			}
			slices.Sort(kinds)
			if got := strings.Join(slices.Compact(kinds), " "); got != c.kinds {
				t.Errorf("refused for %q, want %q", got, c.kinds)
			}
		})
	}
}

// test:leaks-changed-files-are-read-whole (D-721): the changed files that could
// hold a block of several lines are given to gitleaks whole, as they are at the
// head and at the default branch, and no other file is.
func TestLeaksChangedFilesAreReadWhole(t *testing.T) {
	t.Parallel()
	bin, err := Binary(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	seen := filepath.Join(t.TempDir(), "seen")
	const record = `for a; do [ "$p" = --log-opts ] && o=$a; p=$a; done
git -C "$p" log -p --format= $o | grep "^+[^+]" >>"$0"; exec "$BIN" "$@"`
	scan := func(r repo, base string) string {
		_ = os.Remove(seen)
		if _, err := (Scanner{Argv: []string{"env", "BIN=" + bin, "sh", "-c", record, seen}}).Scan(t.Context(), r.dir, base, "HEAD", "main"); err != nil {
			t.Fatal(err)
		}
		out, err := os.ReadFile(seen)
		if err != nil {
			t.Fatal(err)
		}
		return string(out)
	}
	r, base := newRepo(t, map[string]string{"dir a/s.yaml": secretYaml(inlineMark, "old"), "same.yaml": secretYaml(inlineMark, "same"), "a.txt": "a\nplain\n"})
	r.commit(map[string]string{"a.txt": "b\nplain\n"})
	if got := scan(r, base); strings.Contains(got, "+plain") {
		t.Errorf("read whole for nothing:\n%s", got)
	}
	r.commit(map[string]string{"dir a/s.yaml": "# note\n" + secretYaml(inlineMark, "old")})
	got := scan(r, base)
	if n := strings.Count(got, fakeValue("old")); n != 2 || strings.Contains(got, fakeValue("same")) {
		t.Errorf("the changed file was read %d times, want at the head and the default branch:\n%s", n, got)
	}
}

// test:leaks-unread-file-is-an-error (D-721): a file git cannot show is never
// taken for one without the block, at the head or at the default branch.
func TestLeaksUnreadFileIsAnError(t *testing.T) { // not parallel: replaces git
	r, base := newRepo(t, map[string]string{"s.yaml": secretYaml(inlineMark, "old")})
	r.commit(map[string]string{"s.yaml": secretYaml(inlineMark, "new")})
	real, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	fake := t.TempDir()
	testkit.WriteFileMode(t, filepath.Join(fake, "git"), "#!/bin/sh\ncase \"$*\" in *show*:s.yaml) exit 128;; esac\nexec '"+real+"' \"$@\"\n", os.FileMode(0o700))
	t.Setenv("PATH", fake+string(os.PathListSeparator)+os.Getenv("PATH"))
	if got, err := (Scanner{}).Scan(t.Context(), r.dir, base, "HEAD", "main"); err == nil {
		t.Errorf("%v and no error", got)
	}
}
