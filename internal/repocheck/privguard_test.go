//go:build !race

// The whole-tree scan is too slow under the race detector; CI runs it without
// -race in the lint job (.github/workflows/test.yml).

package repocheck

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"

	"github.com/andrewrong/privguard"
)

// repoConfig has no owner-specific value. FOREMAN_PRIVGUARD_EXTRA (comma
// separated literals) lets the owner run the strict version locally.
func repoConfig(t *testing.T, root string) privguard.Config {
	t.Helper()
	cfg := privguard.Config{}
	data, err := os.ReadFile(filepath.Join(root, ".privguard", "allow.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.AllowReasons, err = privguard.ParseAllowReasons(data); err != nil {
		t.Fatal(err)
	}
	for _, lit := range strings.Split(os.Getenv("FOREMAN_PRIVGUARD_EXTRA"), ",") {
		if lit = strings.TrimSpace(lit); lit != "" {
			cfg.Literals = append(cfg.Literals, lit)
		}
	}
	return cfg
}

func trackedFiles(t *testing.T, root string) []string {
	t.Helper()
	cmd := exec.Command("git", "ls-files", "-z")
	cmd.Dir = root
	cmd.Env = privguard.ScrubbedGitEnv()
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("git ls-files: %v", err)
	}
	var files []string
	for _, f := range bytes.Split(out, []byte{0}) {
		if len(f) > 0 {
			files = append(files, string(f))
		}
	}
	return files
}

// TestPrivguard is check:privguard: every tracked file passes the
// P1-P3 rules, without directory or path exemptions (C-09).
func TestPrivguard(t *testing.T) {
	root := repoRoot(t)
	sc, err := privguard.New(repoConfig(t, root))
	if err != nil {
		t.Fatal(err)
	}
	files := trackedFiles(t, root)
	if len(files) == 0 {
		t.Fatal("git ls-files returned nothing")
	}
	// The files are scanned by one worker per CPU: matching every tracked
	// file in one goroutine is slow.
	type result struct {
		findings []privguard.Finding
		err      error
	}
	work := make(chan string)
	results := make(chan result)
	workers := runtime.GOMAXPROCS(0)
	var wg sync.WaitGroup
	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for name := range work {
				p := filepath.Join(root, filepath.FromSlash(name))
				if fi, err := os.Lstat(p); err != nil || !fi.Mode().IsRegular() {
					continue // deleted in the work tree, or a symlink
				}
				content, err := os.ReadFile(p)
				results <- result{sc.Scan(name, content), err}
			}
		}()
	}
	go func() {
		for _, name := range files {
			work <- name
		}
		close(work)
		wg.Wait()
		close(results)
	}()
	for r := range results {
		if r.err != nil {
			t.Error(r.err)
		}
		for _, f := range r.findings {
			t.Errorf("%s", f)
		}
	}
}

// TestPrivguardRuleDocStrict: the pre-push hook ignores allow markers on a
// public repository, so the files that spell the path rules must pass without
// them.
func TestPrivguardRuleDocStrict(t *testing.T) {
	root := repoRoot(t)
	sc, err := privguard.New(repoConfig(t, root))
	if err != nil {
		t.Fatal(err)
	}
	strict := sc.Strict()
	for _, doc := range []string{
		"spec/design/privguard.yaml",
		".pre-commit-config.yaml",
		"tools/hooks/prepush-scan.sh",
		"AGENTS.md",
	} {
		content, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(doc)))
		if err != nil {
			t.Fatal(err)
		}
		for _, f := range strict.Scan(doc, content) {
			t.Errorf("%s", f)
		}
	}
	// The same scanner still reports a real path under each prefix, marker or not.
	for _, p := range []string{"/Us" + "ers/", "/ho" + "me/", "/Vol" + "umes/", "C:" + `\Us` + `ers\`, "/priv" + "ate/tmp/"} {
		got := strict.Scan("notes.txt", []byte("see "+p+"someone/x privguard:allow rule-definition\n"))
		if len(got) != 1 || got[0].Kind != "abs-path" {
			t.Errorf("prefix %d chars: want one abs-path, got %d findings", len(p), len(got))
		}
	}
}
