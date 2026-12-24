package privguard

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const noreplyAddr = "bot@users.noreply.example"

type gateRepo struct {
	t   *testing.T
	dir string
}

func newGateRepo(t *testing.T, files map[string]string) *gateRepo {
	t.Helper()
	r := &gateRepo{t: t, dir: t.TempDir()}
	gitIn(t, r.dir, nil, "init", "-q", "-b", "main")
	r.commit("base", noreplyAddr, files)
	gitIn(t, r.dir, nil, "tag", "base")
	return r
}

func (r *gateRepo) commit(msg, author string, files map[string]string) {
	r.t.Helper()
	for name, body := range files {
		p := filepath.Join(r.dir, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			r.t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			r.t.Fatal(err)
		}
	}
	gitIn(r.t, r.dir, nil, "add", "-A")
	gitIn(r.t, r.dir, []string{"GIT_AUTHOR_NAME=a", "GIT_AUTHOR_EMAIL=" + author,
		"GIT_COMMITTER_NAME=c", "GIT_COMMITTER_EMAIL=" + noreplyAddr}, "commit", "-q", "--allow-empty", "-m", msg)
}

func (r *gateRepo) check(terms string) error {
	r.t.Helper()
	if terms == "" {
		terms = filepath.Join(r.t.TempDir(), "absent-terms.txt")
	}
	return PushGate{TermsPath: terms}.Check(context.Background(), r.dir, "base", "HEAD")
}

func refusal(t *testing.T, err error) *Refusal {
	t.Helper()
	var ref *Refusal
	if !errors.As(err, &ref) {
		t.Fatalf("err = %v, want *Refusal", err)
	}
	return ref
}

func describe(r *Refusal) string {
	var s []string
	for _, f := range r.Findings {
		s = append(s, f.String())
	}
	return strings.Join(s, "\n")
}

func TestPushGateScansAddedLinesWithFileAndLine(t *testing.T) {
	term := "zq" + "alias"
	r := newGateRepo(t, map[string]string{"a.txt": "keep\n"})
	r.commit("work", noreplyAddr, map[string]string{
		"a.txt":     "keep\nsecond\nuses " + term + "\n",
		"sub/b.txt": "ok\nat " + homePath() + "\n",
	})
	terms := filepath.Join(t.TempDir(), "terms.txt")
	if err := os.WriteFile(terms, []byte(term+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	got := describe(refusal(t, r.check(terms)))
	for _, want := range []string{"a.txt@", ":3: owner-literal [P2]", "sub/b.txt@", ":2: abs-path [P2]"} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in:\n%s", want, got)
		}
	}
	if strings.Contains(got, term) || strings.Contains(got, "alice") {
		t.Errorf("findings repeat matched text:\n%s", got)
	}
	// Without the terms list the term is just a word; the path still hits.
	got = describe(refusal(t, r.check(filepath.Join(t.TempDir(), "absent.txt"))))
	if strings.Contains(got, "owner-literal") || !strings.Contains(got, ":2: abs-path") {
		t.Errorf("without terms:\n%s", got)
	}
}

func TestPushGateScansEveryCommitAndBlanksOwnTrailers(t *testing.T) {
	r := newGateRepo(t, map[string]string{"a.txt": "keep\n"})
	r.commit("add", noreplyAddr, map[string]string{"a.txt": "keep\n" + homePath() + "\n"})
	r.commit("remove", noreplyAddr, map[string]string{"a.txt": "keep\n"})
	// The net diff base..HEAD is clean, but the first commit is in the history
	// that a push would publish (D-131 2).
	if got := describe(refusal(t, r.check(""))); !strings.Contains(got, "a.txt@") || !strings.Contains(got, ":2: abs-path [P2]") {
		t.Errorf("findings:\n%s", got)
	}

	r = newGateRepo(t, map[string]string{"a.txt": "keep\n"})
	r.commit("squash\n\nStep-Head: "+strings.Repeat("ab12", 10), noreplyAddr, map[string]string{"a.txt": "keep\nmore\n"})
	if err := r.check(""); err != nil {
		t.Fatalf("foreman's own Step-Head trailer must pass: %v", err)
	}
}

func TestPushGateAppliesP3ToEachCommit(t *testing.T) {
	r := newGateRepo(t, map[string]string{"a.txt": "keep\n"})
	r.commit("add blob", noreplyAddr, map[string]string{"x.bin": "\x00\x01", "big.txt": strings.Repeat("a ", MaxFileBytes)})
	r.commit("remove blob", noreplyAddr, map[string]string{"a.txt": "keep\n"})
	if err := os.Remove(filepath.Join(r.dir, "x.bin")); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(r.dir, "big.txt")); err != nil {
		t.Fatal(err)
	}
	r.commit("gone", noreplyAddr, nil)
	got := describe(refusal(t, r.check("")))
	for _, want := range []string{"x.bin@", "file-type-not-allowed [P3]", "binary [P3]", "big.txt@", "too-large [P3]"} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in:\n%s", want, got)
		}
	}
}

func TestPushGateNeedsATermsPath(t *testing.T) {
	r := newGateRepo(t, map[string]string{"a.txt": "keep\n"})
	if err := (PushGate{}).Check(context.Background(), r.dir, "base", "HEAD"); err == nil {
		t.Fatal("a gate without a terms path must not pass anything")
	}
}

func TestPushGateChecksCommitMetadata(t *testing.T) {
	r := newGateRepo(t, map[string]string{"a.txt": "keep\n"})
	r.commit("fine", noreplyAddr, map[string]string{"a.txt": "keep\nmore\n"})
	r.commit("wrong author", email(), nil)
	r.commit("leaks "+homePath(), noreplyAddr, nil)
	ref := refusal(t, r.check(""))
	got := describe(ref)
	if len(ref.Findings) != 2 || !strings.Contains(got, "author-email [P4]") || !strings.Contains(got, "abs-path [P2]") ||
		!strings.Contains(got, "message:1") {
		t.Errorf("findings:\n%s", got)
	}
	for _, f := range ref.Findings {
		if !strings.HasPrefix(f.File, "commit:") {
			t.Errorf("finding %v", f)
		}
	}
}

func TestPushGateAllowMarkersComeFromBaseOnly(t *testing.T) {
	allow := "reasons:\n  - id: fixture\n    why: a test fixture\n"
	line := func(id string) string { return "p " + homePath() + " privguard:allow " + id + "\n" }
	r := newGateRepo(t, map[string]string{".privguard/allow.yaml": allow})
	r.commit("marked", noreplyAddr, map[string]string{"ok.txt": line("fixture")})
	if err := r.check(""); err != nil {
		t.Fatalf("a marker with a reason registered at base: %v", err)
	}
	// A reason the pushed code registers itself does not count.
	r.commit("self-exempt", noreplyAddr, map[string]string{
		".privguard/allow.yaml": allow + "  - id: mine\n    why: added by the change\n",
		"bad.txt":               line("mine"),
	})
	got := describe(refusal(t, r.check("")))
	if !strings.Contains(got, "bad.txt@") || strings.Contains(got, "ok.txt") {
		t.Errorf("findings:\n%s", got)
	}
}

func TestPushGateUnreadableTermsIsNotARefusal(t *testing.T) {
	r := newGateRepo(t, map[string]string{"a.txt": "keep\n"})
	dir := t.TempDir() // a directory where the list should be: reading fails
	err := r.check(dir)
	if err == nil {
		t.Fatal("an unreadable terms list must stop the push")
	}
	var ref *Refusal
	if errors.As(err, &ref) {
		t.Fatalf("an unreadable list is not a finding the coder can fix: %v", err)
	}
	if strings.Contains(err.Error(), dir) {
		t.Errorf("error leaks the path: %v", err)
	}
}

// D-131: file types the project already tracks at base are allowed (a managed
// project's .tsx or .py), a type it does not have is still refused, and a
// forbidden type stays forbidden even if the project already tracks one.
func TestPushGateAllowsFileTypesTrackedAtBase(t *testing.T) {
	r := newGateRepo(t, map[string]string{"web/app.tsx": "export {}\n", "Pipfile": "x\n", "old.png": "not really\n"})
	r.commit("more of the same", noreplyAddr, map[string]string{"web/b.tsx": "export {}\n", "sub/Pipfile": "y\n"})
	if err := r.check(""); err != nil {
		t.Fatalf("known types refused: %v", err)
	}
	r.commit("new types", noreplyAddr, map[string]string{"x.weird": "hi\n", "screenshot.png": "not really\n"})
	got := describe(refusal(t, r.check("")))
	for _, want := range []string{"x.weird@", "file-type-not-allowed [P3]", "screenshot.png@", "forbidden-file [P3]"} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in:\n%s", want, got)
		}
	}
}

func TestPushGateAllowsPythonVersionPin(t *testing.T) {
	r := newGateRepo(t, map[string]string{"a.txt": "keep\n"})
	r.commit("pin python", noreplyAddr, map[string]string{"tools/valuation/.python-version": "3.13\n"})
	if err := r.check(""); err != nil {
		t.Fatalf(".python-version refused: %v", err)
	}
	r.commit("near miss and binary pin", noreplyAddr, map[string]string{
		"x/.python-versions": "3.13\n",
		"y/.python-version":  "3.13\x00\x01",
		"z/a.python-version": "3.13\n",
	})
	got := describe(refusal(t, r.check("")))
	for _, want := range []string{"x/.python-versions@", "z/a.python-version@", "y/.python-version@", "file-type-not-allowed [P3]", "binary [P3]"} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in:\n%s", want, got)
		}
	}
	if strings.Contains(got, "tools/valuation/.python-version@") {
		t.Errorf("clean pin flagged:\n%s", got)
	}
}

func TestPrivguardKeepPlaceholderAllowed(t *testing.T) {
	r := newGateRepo(t, map[string]string{"a.txt": "keep\n"})
	r.commit("placeholders", noreplyAddr, map[string]string{
		"internal/tailnet/ui/generated/.keep": "",
		"deep/dir/.gitkeep":                   "",
	})
	if err := r.check(""); err != nil {
		t.Fatalf("placeholder refused: %v", err)
	}
	r.commit("near misses and binary", noreplyAddr, map[string]string{
		"x/.keeper":   "",
		"y/.secretrc": "hi\n",
		"z/.keep":     "\x00\x01",
		"w/a.gitkeep": "",
	})
	got := describe(refusal(t, r.check("")))
	for _, want := range []string{"x/.keeper@", "y/.secretrc@", "w/a.gitkeep@", "z/.keep@", "file-type-not-allowed [P3]", "binary [P3]"} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in:\n%s", want, got)
		}
	}
	for _, clean := range []string{"ui/generated/.keep@", "deep/dir/.gitkeep@"} {
		if strings.Contains(got, clean) {
			t.Errorf("placeholder flagged (%s):\n%s", clean, got)
		}
	}
}
