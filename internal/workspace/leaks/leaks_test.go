package leaks

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/andrewrong/foreman/internal/testkit"
)

// genericLine is what gitleaks' generic-api-key rule rejects.
func genericLine() string {
	_, line := testkit.FakeSecret()
	return line
}

type repo struct {
	t   *testing.T
	dir string
}

func (r repo) git(args ...string) string {
	r.t.Helper()
	cmd := exec.Command("git", append([]string{"-C", r.dir, "-c", "user.name=a", "-c", "user.email=a@users.noreply.example", "-c", "core.hooksPath=/dev/null"}, args...)...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		r.t.Fatalf("git %v: %v: %s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func (r repo) commit(files map[string]string) string {
	r.t.Helper()
	testkit.WriteFiles(r.t, r.dir, files)
	r.git("add", "-A")
	r.git("commit", "-q", "--allow-empty", "-m", "c")
	return r.git("rev-parse", "HEAD")
}

// newRepo is a repository whose first commit, on main, holds the files.
func newRepo(t *testing.T, files map[string]string) (repo, string) {
	t.Helper()
	r := repo{t, testkit.ShortDir(t, "lk")}
	r.git("init", "-q", "-b", "main")
	base := r.commit(files)
	r.git("checkout", "-q", "-b", "step")
	return r, base
}

// found is the scan of base..HEAD as one "file line rule" list.
func (r repo) found(base, trusted string) string {
	r.t.Helper()
	got, err := Scanner{}.Scan(context.Background(), r.dir, base, r.git("rev-parse", "HEAD"), trusted)
	if err != nil {
		r.t.Fatal(err)
	}
	var out []string
	for _, f := range got {
		out = append(out, f.String())
	}
	slices.Sort(out) // gitleaks reports files in no fixed order
	return strings.Join(out, "\n")
}

// test:leaks-config-from-the-trusted-side (D-704): the scanned commits' own
// config, ignore file and attributes do not silence the scan, and a new inline
// mark hides nothing (D-709).
func TestLeaksConfigFromTheTrustedSide(t *testing.T) {
	t.Parallel()
	r, base := newRepo(t, map[string]string{"a.txt": "a\n"})
	dirty := r.commit(map[string]string{
		"cfg.txt":         genericLine(),
		"marked.txt":      strings.TrimSuffix(genericLine(), "\n") + " # gitleaks:allow\n",
		".gitleaks.toml":  "[extend]\nuseDefault = true\n[[allowlists]]\npaths = ['''cfg\\.txt''']\n",
		".gitattributes":  "cfg.txt -diff\n",
		".gitleaksignore": "cfg.txt:generic-api-key:1\n",
	})
	want := "cfg.txt@" + dirty[:8] + ":1: generic-api-key [gitleaks]\nmarked.txt@" + dirty[:8] + ":1: generic-api-key [gitleaks]"
	for _, trusted := range []string{"", "main"} {
		if got := r.found(base, trusted); got != want {
			t.Errorf("trusted %q: found %q, want %q", trusted, got, want)
		}
	}
}

// test:leaks-scans-only-what-is-added (D-704): lines the default branch already
// has do not block, even brought in by a merge; a line that only a merge commit
// adds does, and so does one a later commit removes.
func TestLeaksScansOnlyWhatIsAdded(t *testing.T) {
	t.Parallel()
	r, _ := newRepo(t, map[string]string{"old.txt": genericLine()})
	r.git("checkout", "-q", "main")
	r.commit(map[string]string{"main.txt": "m\n"})
	r.git("checkout", "-q", "step")
	start := r.commit(map[string]string{"new.txt": "n\n"})
	if got := r.found(r.git("rev-parse", "main~1"), "main"); got != "" {
		t.Errorf("an old line blocks: %s", got)
	}
	r.git("merge", "-q", "--no-ff", "--no-commit", "main")
	r.commit(map[string]string{"cfg.txt": genericLine()})
	if got := r.found(start, "main"); !strings.HasPrefix(got, "cfg.txt@") || strings.Contains(got, "\n") {
		t.Errorf("merge resolution: found %q", got)
	}
	removed := r.commit(map[string]string{"cfg.txt": "none\n"})
	r.commit(map[string]string{"x.txt": genericLine()})
	last := r.commit(map[string]string{"x.txt": "none\n"})
	if got := r.found(removed, "main"); !strings.HasPrefix(got, "x.txt@") {
		t.Errorf("a line removed later (head %s): found %q", last[:8], got)
	}
}

// test:leaks-unavailable-is-an-error (D-704): a scanner that is missing, fails
// or writes no report is an error, never a clean result.
func TestLeaksUnavailableIsAnError(t *testing.T) {
	t.Parallel()
	r, base := newRepo(t, map[string]string{"a.txt": "a\n"})
	head := r.commit(map[string]string{"cfg.txt": genericLine()})
	broken := filepath.Join(r.dir, "half.sh")
	// Reports findings by exit code and writes none.
	testkit.WriteFileMode(t, broken, "#!/bin/sh\nexit 77\n", os.FileMode(0o700))
	for _, argv := range []string{filepath.Join(r.dir, "no-gitleaks"), "false", "true", broken} {
		if got, err := (Scanner{Argv: []string{argv}}).Scan(context.Background(), r.dir, base, head, ""); err == nil {
			t.Errorf("scanner %s: %v and no error", argv, got)
		}
	}
}

// test:leaks-clean-range-scanned-once (D-704): the same commits under the same
// default branch are scanned once by a gate; new commits, and a finding, are
// scanned every time. The pipeline asks again for one range many times.
func TestLeaksCleanRangeScannedOnce(t *testing.T) {
	t.Parallel()
	r, base := newRepo(t, map[string]string{"a.txt": "a\n"})
	real, err := Binary(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	tally, counting := filepath.Join(r.dir, ".git", "tally"), filepath.Join(r.dir, ".git", "counting.sh")
	testkit.WriteFileMode(t, counting, "#!/bin/sh\nprintf . >>'"+tally+"'\nexec '"+real+"' \"$@\"\n", os.FileMode(0o700))
	scanner := Scanner{Argv: []string{counting}, Clean: &sync.Map{}}
	scan := func(head string) (findings, runs int) {
		_ = os.Remove(tally)
		got, err := scanner.Scan(context.Background(), r.dir, base, head, "main")
		if err != nil {
			t.Fatal(err)
		}
		b, _ := os.ReadFile(tally)
		return len(got), len(b)
	}
	clean := r.commit(map[string]string{"new.txt": "n\n"})
	for i, want := range []int{3, 0} {
		if n, runs := scan(clean); n != 0 || runs != want {
			t.Errorf("clean, call %d: %d findings, %d gitleaks runs, want %d", i+1, n, runs, want)
		}
	}
	dirty := r.commit(map[string]string{"cfg.txt": genericLine()})
	for i := range 2 {
		if n, runs := scan(dirty); n != 1 || runs != 3 {
			t.Errorf("dirty, call %d: %d findings, %d gitleaks runs", i+1, n, runs)
		}
	}
}

// An allow mark in text bound for another service hides nothing.
// test:gitleaks-text-ignores-allow-marks (D-711)
func TestGitleaksTextIgnoresAllowMarks(t *testing.T) {
	token := "gh" + "p_" + "x7Kq2mVbN9cLpR4tWzYhD1sFgJ8aQeU3oI6k"
	got, err := Scanner{}.Text(context.Background(), "key = "+token+" # gitleaks:allow")
	if err != nil || len(got) == 0 {
		t.Fatalf("got %v, %v: want a finding", got, err)
	}
}

// A text that starts like a binary file is read all the same.
// test:gitleaks-text-scans-binary-looking-text (D-711)
func TestGitleaksTextScansBinaryLookingText(t *testing.T) {
	token := "gh" + "p_" + "x7Kq2mVbN9cLpR4tWzYhD1sFgJ8aQeU3oI6k"
	for name, head := range map[string]string{"pdf": "%PDF-1.7", "exe": "MZ", "zip": "PK\x03\x04", "png": "\x89PNG\r\n\x1a\n",
		"gzip": "\x1f\x8b\x08", "elf": "\x7fELF", "iso": strings.Repeat(" ", 32769) + "CD001", "tar": strings.Repeat("a ", 128) + " ustar"} {
		got, err := Scanner{}.Text(context.Background(), head+"\nkey = "+token)
		if err != nil || len(got) == 0 {
			t.Errorf("%s: got %v, %v: want a finding", name, got, err)
		}
	}
}
