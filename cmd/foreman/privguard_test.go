package main

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/testkit"
)

const scanFailTail = "共 %d 处命中，禁止首次发布；历史里的值要改写提交才能清除，工作树里删除不够\n"

// scanRepo runs "foreman privguard scan <dir>" with FOREMAN_HOME at home and
// returns the exit code and both streams.
func scanRepo(t *testing.T, home, dir string) (int, string, string) {
	t.Helper()
	t.Setenv("FOREMAN_HOME", home)
	var out, errb bytes.Buffer
	code := run([]string{"privguard", "scan", dir}, &out, &errb)
	return code, out.String(), errb.String()
}

func homeWithTerms(t *testing.T, global string) string {
	t.Helper()
	home := keeperHome(t, "")
	writeConfig(t, home, map[string]string{"sensitive-terms.txt": global})
	return home
}

func tail(n int) string {
	return fmt.Sprintf(scanFailTail, n)
}

// test:privguard-scan-clean-repo (D-483): a repository whose tree and every
// commit are clean exits 0 and says so.
func TestPrivguardScanCleanRepo(t *testing.T) {
	home := homeWithTerms(t, "zorkmid\n")
	dir := testkit.NewRepo(t, map[string]string{"a.txt": "hello\n"})
	code, out, errb := scanRepo(t, home, dir)
	if code != 0 || out != "隐私扫描通过：工作树与全部提交都没有命中，可以首次发布\n" || errb != "" {
		t.Fatalf("code %d\nstdout: %q\nstderr: %q", code, out, errb)
	}
}

// test:privguard-scan-finds-leak-in-old-commit (D-483): a value added in an
// early commit and deleted from the tree later is still found, by commit and
// line, and the value itself is not printed.
func TestPrivguardScanFindsLeakInOldCommit(t *testing.T) {
	home := homeWithTerms(t, "zorkmid\n")
	dir := testkit.NewRepo(t, map[string]string{"a.txt": "hello\n"})
	testkit.WriteFile(t, dir+"/notes.txt", "ok\nroot="+strings.Join([]string{"/Us", "ers/alice/work"}, "")+"\n")
	old := testkit.CommitAll(t, dir, "add notes")
	if err := os.Remove(filepath.Join(dir, "notes.txt")); err != nil {
		t.Fatal(err)
	}
	testkit.CommitAll(t, dir, "drop notes")

	code, out, _ := scanRepo(t, home, dir)
	want := "命中：notes.txt@" + old[:8] + ":2: abs-path [P2]\n" + tail(1)
	if code != 1 || out != want {
		t.Fatalf("code %d\nstdout: %q\nwant:   %q", code, out, want)
	}
}

// test:privguard-scan-all-branches (D-483): a leak that only a side branch
// holds is found, so is a leak in the very first commit and in the tree.
func TestPrivguardScanAllBranches(t *testing.T) {
	home := homeWithTerms(t, "zorkmid\n")
	dir := testkit.NewRepo(t, map[string]string{"a.txt": "see " + strings.Join([]string{"/Vol", "umes/disk/x"}, "") + "\n"})
	first := testkit.Git(t, dir, "rev-parse", "HEAD")
	testkit.Git(t, dir, "checkout", "-q", "-b", "side")
	testkit.WriteFile(t, dir+"/b.txt", "ip "+strings.Join([]string{"10.", "20.", "30.", "40"}, "")+"\n")
	side := testkit.CommitAll(t, dir, "side")
	testkit.Git(t, dir, "checkout", "-q", "main")

	code, out, _ := scanRepo(t, home, dir)
	want := "命中：a.txt:1: abs-path [P2]\n" +
		"命中：a.txt@" + first[:8] + ":1: abs-path [P2]\n" +
		"命中：b.txt@" + side[:8] + ":1: ipv4 [P2]\n" + tail(3)
	if code != 1 || out != want {
		t.Fatalf("code %d\nstdout: %q\nwant:   %q", code, out, want)
	}
}

// test:privguard-scan-commit-identity (D-483): a commit whose author is not a
// noreply address is found by its full commit id, though the tree is clean.
func TestPrivguardScanCommitIdentity(t *testing.T) {
	home := homeWithTerms(t, "zorkmid\n")
	dir := testkit.NewRepo(t, map[string]string{"a.txt": "hello\n"})
	testkit.WriteFile(t, dir+"/b.txt", "more\n")
	testkit.Git(t, dir, "add", "-A")
	testkit.Git(t, dir, "-c", "user.email="+strings.Join([]string{"alice", "@", "corp.", "io"}, ""), "commit", "-q", "-m", "work")
	id := testkit.Git(t, dir, "rev-parse", "HEAD")

	code, out, _ := scanRepo(t, home, dir)
	want := "命中：commit:" + id + ": author-email [P4]\n" +
		"命中：commit:" + id + ": committer-email [P4]\n" + tail(2)
	if code != 1 || out != want {
		t.Fatalf("code %d\nstdout: %q\nwant:   %q", code, out, want)
	}
}

// test:privguard-scan-owner-terms (D-483): a hit of the owner's global list,
// and of the terms list of the project whose repo_path is the scanned directory.
func TestPrivguardScanOwnerTerms(t *testing.T) {
	home := homeWithTerms(t, "zorkmid\n")
	dir := testkit.NewRepo(t, map[string]string{"a.txt": "pay in zorkmid\n"})
	first := testkit.Git(t, dir, "rev-parse", "HEAD")
	code, out, _ := scanRepo(t, home, dir)
	want := "命中：a.txt:1: owner-literal [P2]\n" +
		"命中：a.txt@" + first[:8] + ":1: owner-literal [P2]\n" + tail(2)
	if code != 1 || out != want {
		t.Fatalf("global term: code %d\nstdout: %q\nwant:   %q", code, out, want)
	}

	other := testkit.NewRepo(t, map[string]string{"a.txt": "ship the quuxplan\n"})
	if code, _, _ := scanRepo(t, home, other); code != 0 {
		t.Fatalf("a project term of no project hit: code %d", code)
	}
	writeConfig(t, home, map[string]string{
		"projects/pub.toml":      "repo_path = \"" + other + "\"\ngithub_repo = \"acme/pub\"\ndefault_branch = \"main\"\nl0 = [[\"true\"]]\n",
		"projects/pub.terms.txt": "quuxplan\n",
	})
	first = testkit.Git(t, other, "rev-parse", "HEAD")
	code, out, _ = scanRepo(t, home, other)
	want = "命中：a.txt:1: owner-literal [P2]\n" +
		"命中：a.txt@" + first[:8] + ":1: owner-literal [P2]\n" + tail(2)
	if code != 1 || out != want {
		t.Fatalf("project term: code %d\nstdout: %q\nwant:   %q", code, out, want)
	}
}

// test:privguard-scan-usage (D-483): no directory, another verb, a directory
// that is not a git repository and a missing terms list are errors (2), never
// "clean".
func TestPrivguardScanUsage(t *testing.T) {
	t.Setenv("FOREMAN_HOME", homeWithTerms(t, "zorkmid\n"))
	const usageLine = "usage: foreman privguard scan <dir>\n"
	for _, args := range [][]string{{"privguard"}, {"privguard", "scan"}, {"privguard", "redact", "x"}, {"privguard", "scan", "a", "b"}} {
		var out, errb bytes.Buffer
		if code := run(args, &out, &errb); code != 2 || errb.String() != usageLine || out.Len() != 0 {
			t.Fatalf("%v: code %d stdout %q stderr %q", args, code, out.String(), errb.String())
		}
	}
	home := homeWithTerms(t, "zorkmid\n")
	notRepo := t.TempDir()
	if code, out, errb := scanRepo(t, home, notRepo); code != 2 || out != "" || !strings.HasPrefix(errb, "foreman privguard scan: ") || !strings.Contains(errb, "not a git repository") {
		t.Fatalf("not a repository: code %d stdout %q stderr %q", code, out, errb)
	}
	dir := testkit.NewRepo(t, map[string]string{"a.txt": "hello\n"})
	if code, out, errb := scanRepo(t, keeperHome(t, ""), dir); code != 2 || out != "" || errb != "foreman privguard scan: the owner's sensitive-terms list is missing, unreadable or empty (config/sensitive-terms.txt)\n" {
		t.Fatalf("no terms list: code %d stdout %q stderr %q", code, out, errb)
	}
}
