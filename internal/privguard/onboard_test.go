package privguard

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func termA() string { return "zq" + "alpha-alias" }
func termB() string { return "zq" + "beta-alias" }

func writeFile(t *testing.T, path, body string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestEnsureTermsFileCreatesOnceAndNeverOverwrites(t *testing.T) {
	p := filepath.Join(t.TempDir(), "config", "projects", "demo.terms.txt")
	created, err := EnsureTermsFile(p, ProjectTermsTemplate)
	if err != nil || !created {
		t.Fatalf("first call = %v, %v; want created", created, err)
	}
	if fi, err := os.Stat(p); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("stat = %v, %v; want mode 0600", fi, err)
	}
	if got := StateOfTerms(p); got != TermsEmpty {
		t.Fatalf("a fresh template is %v, want TermsEmpty (comment-only)", got)
	}
	writeFile(t, p, termA()+"\n")
	if created, err := EnsureTermsFile(p, ProjectTermsTemplate); err != nil || created {
		t.Fatalf("second call = %v, %v; want untouched", created, err)
	}
	if got := StateOfTerms(p); got != TermsFilled {
		t.Fatalf("an owner-filled file is %v, want TermsFilled", got)
	}
}

// A comment-only file the owner wrote by hand is as unconfirmed as the
// template: the state is decided by content, not by comparison.
func TestStateOfTermsByContent(t *testing.T) {
	dir := t.TempDir()
	for _, c := range []struct {
		body string
		want TermsState
	}{
		{"# my own words\n\n   \n# more\n", TermsEmpty},
		{"# note\n" + termA() + "\n", TermsFilled},
		{"", TermsEmpty},
	} {
		p := filepath.Join(dir, "x.txt")
		writeFile(t, p, c.body)
		if got := StateOfTerms(p); got != c.want {
			t.Errorf("body %q: state %v, want %v", c.body, got, c.want)
		}
	}
	if got := StateOfTerms(filepath.Join(dir, "absent.txt")); got != TermsMissing {
		t.Errorf("absent file: %v, want TermsMissing", got)
	}
}

// The global list is always in force: a project list that is missing or only
// comments leaves the global terms blocking; a project list adds to it.
func TestPushGateGlobalTermsAlwaysApplyProjectTermsAdd(t *testing.T) {
	r := newGateRepo(t, map[string]string{"a.txt": "base\n"})
	r.commit("change", noreplyAddr, map[string]string{"a.txt": "base\nvalue " + termA() + "\n"})
	dir := t.TempDir()
	global := filepath.Join(dir, "global.txt")
	writeFile(t, global, termA()+"\n")
	project := filepath.Join(dir, "demo.terms.txt")
	gate := func() error {
		return PushGate{TermsPath: global, ProjectTermsPath: project}.Check(context.Background(), r.dir, "base", "HEAD")
	}
	if refusal(t, gate()).Findings[0].Kind != KindTerm { // project file missing
		t.Fatal("a missing project list must leave the global terms blocking")
	}
	writeFile(t, project, "# only comments\n")
	if refusal(t, gate()).Findings[0].Kind != KindTerm {
		t.Fatal("a comment-only project list must leave the global terms blocking")
	}
	// A term only the project list has is added; the global one still counts.
	r.commit("second", noreplyAddr, map[string]string{"b.txt": "x " + termB() + "\n"})
	writeFile(t, global, "# nothing\n")
	writeFile(t, project, termB()+"\n")
	if err := gate(); err == nil {
		t.Fatal("a project term must block")
	}
	writeFile(t, project, "# nothing\n")
	if err := gate(); err != nil {
		t.Fatalf("with no terms the same commits pass: %v", err)
	}
	// TermsChecker (PR text) merges both lists as well.
	writeFile(t, global, termA()+"\n")
	writeFile(t, project, termB()+"\n")
	c, n, err := TermsChecker{Path: global, ProjectPath: project}.Check("ok\n" + termA() + "\n" + termB() + "\nfine")
	if err != nil || n != 2 || strings.Contains(c.String(), "zq") {
		t.Fatalf("checker = %q, %d, %v; want both term lines replaced", c.String(), n, err)
	}
	if _, n, _ := (TermsChecker{Path: global, ProjectPath: filepath.Join(dir, "absent.txt")}).Check(termA()); n != 1 {
		t.Fatal("a missing project list must leave the global terms in force in PR text")
	}
}

func TestScanTreeBaselineGroupsByKindAndFindsTerms(t *testing.T) {
	path := homePath() // a report-only P2 hit in a lock-like file
	r := newGateRepo(t, map[string]string{
		"go.sum":    "mod " + path + "\nmod2 " + path + "\n",
		"src/a.txt": "contact: someone@" + "example.org\nalias " + termA() + " here\n",
		"bin.dat":   "head\x00\x01\x02",
		"clean.txt": "nothing here\n",
	})
	ctx := context.Background()
	b, err := ScanTree(ctx, r.dir, "HEAD", nil)
	if err != nil {
		t.Fatal(err)
	}
	if b.TermHits() != 0 || b.Total() == 0 {
		t.Fatalf("without terms: %d term hits, %d total; want 0 and some report-only hits", b.TermHits(), b.Total())
	}
	if b.Skipped != 1 || b.Files != 3 {
		t.Fatalf("files %d skipped %d, want 3 and 1 (the binary)", b.Files, b.Skipped)
	}
	b, err = ScanTree(ctx, r.dir, "HEAD", []string{termA()})
	if err != nil {
		t.Fatal(err)
	}
	if b.TermHits() != 1 {
		t.Fatalf("term hits = %d, want 1", b.TermHits())
	}
	for _, k := range b.Kinds {
		if k.Kind == KindTerm && (len(k.Top) != 1 || k.Top[0].File != "src/a.txt") {
			t.Errorf("term summary %+v, want src/a.txt", k)
		}
		for _, f := range k.Top {
			if strings.Contains(f.File, termA()) {
				t.Errorf("summary leaks matched text: %+v", k)
			}
		}
	}
	// A term inside a longer match of another rule still counts as a term.
	r.commit("more", noreplyAddr, map[string]string{"c.txt": "mail " + termB() + "@" + "example.org\n"})
	b, err = ScanTree(ctx, r.dir, "HEAD", []string{termB()})
	if err != nil || b.TermHits() != 1 {
		t.Fatalf("term inside an email: %d hits, %v; want 1", b.TermHits(), err)
	}
}

func TestSecretScanWorkflows(t *testing.T) {
	good := "name: s\non:\n  pull_request:\njobs:\n  j:\n    steps:\n      - uses: gitleaks/gitleaks-action@v2\n"
	flow := "on: [push]\njobs:\n  j:\n    steps:\n      - run: trufflehog filesystem .\n"
	list := "on:\n  - pull_request\njobs:\n  j:\n    steps:\n      - run: gitleaks detect\n"
	noTrigger := "on:\n  schedule:\n    - cron: '0 0 * * *'\njobs:\n  j:\n    steps:\n      - run: gitleaks detect\n"
	noScan := "on:\n  push:\njobs:\n  j:\n    steps:\n      - run: go test ./...\n"
	got := SecretScanWorkflows(map[string]string{"a.yml": good, "b.yml": flow, "c.yml": list, "d.yml": noTrigger, "e.yml": noScan})
	if strings.Join(got, ",") != "a.yml,b.yml,c.yml" {
		t.Fatalf("workflows = %v, want a, b and c only", got)
	}
}
