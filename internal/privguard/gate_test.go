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
	for _, want := range []string{"a.txt:3: owner-literal [P2]", "sub/b.txt:2: abs-path [P2]"} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in:\n%s", want, got)
		}
	}
	if strings.Contains(got, term) || strings.Contains(got, "alice") {
		t.Errorf("findings repeat matched text:\n%s", got)
	}
	// Without the terms list the term is just a word; the path still hits.
	got = describe(refusal(t, r.check(filepath.Join(t.TempDir(), "absent.txt"))))
	if strings.Contains(got, "owner-literal") || !strings.Contains(got, "sub/b.txt:2") {
		t.Errorf("without terms:\n%s", got)
	}
}

func TestPushGateIgnoresRemovedLinesAndOwnTrailers(t *testing.T) {
	r := newGateRepo(t, map[string]string{"a.txt": "keep\n"})
	r.commit("add", noreplyAddr, map[string]string{"a.txt": "keep\n" + homePath() + "\n"})
	r.commit("remove", noreplyAddr, map[string]string{"a.txt": "keep\n"})
	// The net diff base..HEAD is clean: the gate judges what the range adds.
	// (The history still holds the line; see the report on D-126.)
	if err := r.check(""); err != nil {
		t.Fatalf("clean net diff: %v", err)
	}
	r.commit("squash\n\nStep-Head: "+strings.Repeat("ab12", 10), noreplyAddr, nil)
	if err := r.check(""); err != nil {
		t.Fatalf("foreman's own Step-Head trailer must pass: %v", err)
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
	if !strings.Contains(got, "bad.txt:1") || strings.Contains(got, "ok.txt") {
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
