package repocheck

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"go.yaml.in/yaml/v3"

	"github.com/andrewrong/foreman/internal/testkit"
)

// TestCiGoCacheTrim is D-627: a shard saves only the build-cache entries its run
// used, so the cache restored and saved on every run stops growing. The go
// command refreshes the mtime of an entry it uses when it is over an hour old.
func TestCiGoCacheTrim(t *testing.T) {
	t.Parallel()
	root := repoRoot(t)
	dir := t.TempDir()
	stale := time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC)
	files := map[string]struct{ old, kept bool }{
		"0a/0a11-a": {old: true}, "0a/0a22-d": {old: true},
		"0a/0a33-a": {kept: true}, "0b/0b44-d": {kept: true},
		"README": {old: true, kept: true},
	}
	for name, f := range files {
		p := filepath.Join(dir, name)
		testkit.WriteFile(t, p, "x")
		if f.old {
			if err := os.Chtimes(p, stale, stale); err != nil {
				t.Fatal(err)
			}
		}
	}
	trim := func(dir string) {
		t.Helper()
		out, err := exec.Command("bash", filepath.Join(root, "tools", "ci", "trim-go-cache.sh"), dir).CombinedOutput()
		if err != nil {
			t.Fatalf("trim-go-cache.sh %s: %v\n%s", dir, err, out)
		}
	}
	trim(dir)
	for name, f := range files {
		if _, err := os.Stat(filepath.Join(dir, name)); (err == nil) != f.kept {
			t.Errorf("%s: kept = %v, want %v", name, err == nil, f.kept)
		}
	}
	trim(filepath.Join(dir, "absent")) // a job that never built anything
}

// TestCiShardTrimsBeforeSave is D-627: the test-shard job trims before it saves.
func TestCiShardTrimsBeforeSave(t *testing.T) {
	t.Parallel()
	raw, err := os.ReadFile(filepath.Join(repoRoot(t), ".github", "workflows", "test.yml"))
	if err != nil {
		t.Fatal(err)
	}
	var wf struct {
		Jobs map[string]struct {
			Steps []struct{ Name, Run string }
		}
	}
	if err := yaml.Unmarshal(raw, &wf); err != nil {
		t.Fatal(err)
	}
	trimmed := false
	for _, s := range wf.Jobs["test-shard"].Steps {
		if strings.Contains(s.Run, "tools/ci/trim-go-cache.sh") {
			trimmed = true
		}
		if s.Name == "save Go caches" {
			if !trimmed {
				t.Error("test-shard saves the Go caches without trimming them first")
			}
			return
		}
	}
	t.Error("test-shard has no step named \"save Go caches\"")
}

// TestCiShardKeepsNoOverBudgetResults is D-737: a run that failed the budget
// step saves no Go cache. A rerun restores the newest cache, and a package
// whose result is cached takes no time, so it would pass without running again.
func TestCiShardKeepsNoOverBudgetResults(t *testing.T) {
	t.Parallel()
	raw, err := os.ReadFile(filepath.Join(repoRoot(t), ".github", "workflows", "test.yml"))
	if err != nil {
		t.Fatal(err)
	}
	var wf struct {
		Jobs map[string]struct {
			Steps []struct{ ID, Name, If, Run, Uses string }
		}
	}
	if err := yaml.Unmarshal(raw, &wf); err != nil {
		t.Fatal(err)
	}
	budget, saves := "", 0
	for _, s := range wf.Jobs["test-shard"].Steps {
		if strings.Contains(s.Run, "^TestTest(Budget|Slow)$") {
			budget = s.ID
		}
		if strings.HasPrefix(s.Uses, "actions/cache/save@") {
			saves++
			if budget == "" || !strings.Contains(s.If, "&& steps."+budget+".outcome != 'failure'") {
				t.Errorf("%q saves the cache of a run over budget: if = %q", s.Name, s.If)
			}
		}
	}
	if saves != 1 {
		t.Errorf("test-shard saves the cache %d times, want once", saves)
	}
}
