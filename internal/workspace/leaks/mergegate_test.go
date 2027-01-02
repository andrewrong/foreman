package leaks

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"path/filepath"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/testkit"
	"github.com/andrewrong/privguard"
)

const gateWord = "fixtureownerword"

// test:merge-head-gate-rerun (D-740): before a merge, a head that passed is not
// scanned again while the word lists stay; a scan that fails is no pass.
// What is cheap still looks at every commit, one GitHub has and foreman did
// not make too, binary files included.
func TestMergeHeadGateRerun(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dir := testkit.ShortDir(t, "foreman-mg-")
	testkit.Git(t, dir, "init", "-q", "-b", "main")
	testkit.Git(t, dir, "commit", "-q", "--allow-empty", "-m", "seed")
	base := strings.TrimSpace(testkit.Git(t, dir, "rev-parse", "HEAD"))
	commit := func(files map[string]string) string {
		testkit.WriteFiles(t, dir, files)
		testkit.Git(t, dir, "add", "-A")
		testkit.Git(t, dir, "commit", "-q", "-m", "change")
		return strings.TrimSpace(testkit.Git(t, dir, "rev-parse", "HEAD"))
	}
	terms := filepath.Join(t.TempDir(), "terms.txt")
	testkit.WriteFile(t, terms, gateWord+"\n")
	gate := privguard.PushGate{TermsPath: terms}
	head := commit(map[string]string{"a.txt": "clean\n"})

	var p Passes
	broken := errors.New("gitleaks gate could not run")
	result, scans := broken, 0
	run := func(head string, merge bool) error {
		return p.Run(ctx, gate, dir, base, head, merge, func() error { scans++; return result })
	}
	if err := run(head, true); !errors.Is(err, broken) {
		t.Fatalf("a scan that fails: %v", err)
	}
	result = nil
	if err := run(head, false); err != nil { // the push
		t.Fatal(err)
	}
	result = broken
	if err := run(head, true); err != nil || scans != 2 {
		t.Fatalf("a head that passed was scanned again: %v, %d scans", err, scans)
	}
	testkit.WriteFile(t, terms, gateWord+"\nanotherfixtureword\n")
	if err := run(head, true); !errors.Is(err, broken) {
		t.Fatalf("new words, yet the head was not checked again: %v", err)
	}

	// A passed head that holds a binary file with a listed word, as a push over
	// a commit made on GitHub leaves it: the merge still finds it.
	testkit.Git(t, dir, "config", "user.name", "someone")
	dirty := commit(map[string]string{"blob.bin": "\x00\x01 " + gateWord + " \x00"})
	result = nil
	if err := run(dirty, false); err != nil {
		t.Fatal(err)
	}
	var refused *privguard.Refusal
	if err := run(dirty, true); !errors.As(err, &refused) || !strings.Contains(refused.Findings[0].File, "blob.bin") {
		t.Fatalf("a listed word in a binary file: %v", err)
	}
}

// test:pr-text-builtin-rules (D-740): the built-in rules reach every text sent
// to GitHub, not only the word list.
// What is replaced leaves a log line with the
// requirement, field, line, kind and count, and not the word.
func TestPrTextBuiltinRules(t *testing.T) {
	t.Parallel()
	terms := filepath.Join(t.TempDir(), "terms.txt")
	testkit.WriteFile(t, terms, gateWord+"\n")
	var log bytes.Buffer
	c := Field(TextChecker(privguard.PushGate{TermsPath: terms}, func() error { return nil }, nil, slog.New(slog.NewTextHandler(&log, nil))), "r9", "body")
	if _, _, err := c.Check("clean"); err != nil || log.Len() != 0 {
		t.Fatalf("a clean text: err %v log %s", err, log.String())
	}
	private := []string{"someone@" + "corp-fixture.io", "/" + "Us" + "ers/someone/x", "db.corp-fixture.io:" + "5432", "10.20." + "30.40", "with " + gateWord, "fd12" + ":" + "3456" + ":" + "789a" + "::" + "1f"}
	out, n, err := c.Check("keep\n" + strings.Join(private, "\n"))
	if err != nil || n != len(private) {
		t.Errorf("replaced %d of %d, err %v:\n%s", n, len(private), err, out.String())
	}
	for i, p := range private {
		if strings.Contains(out.String(), p) || strings.Contains(log.String(), p) {
			t.Errorf("line %d was sent or logged", i+2)
		}
	}
	for _, want := range []string{"req=r9", "field=body", "2:email", "6:owner-literal", "7:ipv6", "count=6"} {
		if !strings.Contains(log.String(), want) {
			t.Errorf("log lacks %s: %s", want, log.String())
		}
	}
}

// Before a merge only two things of a commit object refuse nothing (D-740):
// whose it is, and the signature GitHub puts on its own commits. Any other
// header no scanner reads does.
func TestMergeHeadWholeHeaders(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dir := testkit.ShortDir(t, "wh")
	testkit.Git(t, dir, "init", "-q", "-b", "main")
	testkit.Git(t, dir, "commit", "-q", "--allow-empty", "-m", "seed")
	base := strings.TrimSpace(testkit.Git(t, dir, "rev-parse", "HEAD"))
	tree := strings.TrimSpace(testkit.Git(t, dir, "rev-parse", "HEAD^{tree}"))
	terms := filepath.Join(t.TempDir(), "terms.txt")
	testkit.WriteFile(t, terms, gateWord+"\n")
	const github = "GitHub <noreply@github.com>"
	const other = "someone <someone@users.noreply.example>"
	const signature = "gpgsig -----BEGIN PGP SIGNATURE-----\n \n abc\n -----END PGP SIGNATURE-----\n"
	for _, c := range []struct {
		name, committer, headers string
		refused                  bool
	}{
		{"someone else's commit", other, "", false},
		{"signed by GitHub", github, signature, false},
		{"signed by someone", other, signature, true},
		{"a tag behind GitHub's signature", github, signature + "mergetag object " + base + "\n", true},
		{"an unknown header", github, "x-note held\n", true},
	} {
		file := filepath.Join(t.TempDir(), "commit")
		testkit.WriteFile(t, file, "tree "+tree+"\nparent "+base+"\nauthor "+other+" 1800000000 +0000\ncommitter "+
			c.committer+" 1800000000 +0000\n"+c.headers+"\nchange\n")
		sha := strings.TrimSpace(testkit.Git(t, dir, "hash-object", "-t", "commit", "-w", file))
		found, err := Whole(ctx, privguard.PushGate{TermsPath: terms}, dir, base, sha)
		if err != nil || (len(found) > 0) != c.refused || (c.refused && found[0].Kind != "commit-header") {
			t.Errorf("%s: found %v, err %v", c.name, found, err)
		}
	}
}
